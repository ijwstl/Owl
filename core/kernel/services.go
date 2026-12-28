package kernel

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/agent"
	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/plugin"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/terminal"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultAuditLogLimit = 100
	maxAuditLogLimit     = 1000
	dailyDateLayout      = "2006-01-02"
)

// Services bundles all Owl service facades bound to both Wails v3 and the HTTP REST bridge.
type Services struct {
	App         *AppService
	Workspaces  *WorkspaceService
	Sessions    *SessionService
	Approvals   *ApprovalService
	Jobs        *JobService
	Memory      *MemoryService
	Models      *ModelService
	Diagnostics *DiagnosticsService
	Plugins     *PluginService
	Skills      *SkillService
	MCP         *MCPService
	Tools       *ToolService
	Market      *MarketService
	Retrieval   *RetrievalService
	Schedules   *ScheduleService
	Analytics   *AnalyticsService
	Terminals   *TerminalService
	Channels    *ChannelService
	Runtimes    *RuntimeService
	Users       *UserService
	LANRooms    *LANRoomService
	Hosts       *HostService
}

// Services constructs all service facades sharing the same underlying Kernel instance.
func (k *Kernel) Services() *Services {
	runtimes := NewRuntimeService(k)
	sessions := NewSessionService(k)
	sessions.runtimes = runtimes
	return &Services{
		App:         NewAppService(k),
		Workspaces:  NewWorkspaceService(k),
		Sessions:    sessions,
		Approvals:   NewApprovalService(k),
		Jobs:        NewJobService(k),
		Memory:      NewMemoryService(k),
		Models:      NewModelService(k),
		Diagnostics: NewDiagnosticsService(k),
		Plugins:     NewPluginService(k),
		Skills:      NewSkillService(k),
		MCP:         NewMCPService(k),
		Tools:       NewToolService(k),
		Market:      NewMarketService(k),
		Retrieval:   NewRetrievalService(k),
		Schedules:   NewScheduleService(k),
		Analytics:   NewAnalyticsService(k),
		Terminals:   NewTerminalService(k),
		Channels:    NewChannelService(k),
		Runtimes:    runtimes,
		Users:       NewUserService(k),
		LANRooms:    NewLANRoomService(k),
		Hosts:       NewHostService(k),
	}
}

func defaultCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// ---------------------------------------------------------------------------
// 1. AppService
// ---------------------------------------------------------------------------

// AppCapabilities advertises active microkernel capabilities to the desktop frontend.
type AppCapabilities struct {
	BM25Retrieval    bool `json:"bm25_retrieval"`
	HybridRetrieval  bool `json:"hybrid_retrieval"`
	Subagents        bool `json:"subagents"`
	BackgroundJobs   bool `json:"background_jobs"`
	MemoryStaging    bool `json:"memory_staging"`
	EncryptedBundles bool `json:"encrypted_bundles"`
}

// AppInfo summarizes runtime environment, branding, locks, and storage health.
type AppInfo struct {
	AppName        string               `json:"app_name"`
	AppID          string               `json:"app_id"`
	AppVersion     string               `json:"app_version"`
	DataDir        string               `json:"data_dir"`
	PluginsDir     string               `json:"plugins_dir"`
	OS             string               `json:"os"`
	Arch           string               `json:"arch"`
	Hostname       string               `json:"hostname,omitempty"`
	GoVersion      string               `json:"go_version"`
	LogLevel       string               `json:"log_level"`
	BuiltinPlugins []string             `json:"builtin_plugins"`
	LockedPaths    []string             `json:"locked_paths"`
	DBHealth       storage.HealthReport `json:"db_health"`
	Capabilities   AppCapabilities      `json:"capabilities"`
}

// AppService exposes application metadata and hot-reloadable configuration controls.
type AppService struct {
	k *Kernel
}

// NewAppService creates an AppService bound to k.
func NewAppService(k *Kernel) *AppService {
	return &AppService{k: k}
}

// GetAppInfo returns branding, runtime version, paths, locks, capabilities, and SQLite health.
func (s *AppService) GetAppInfo() AppInfo {
	cfg := s.k.Config.Current().Clone()
	var health storage.HealthReport
	if s.k.DB != nil {
		health = s.k.DB.HealthCheck(context.Background())
	}
	logLevel := cfg.Runtime.LogLevel
	if s.k.Logging != nil {
		logLevel = s.k.Logging.Level()
	}
	hostname, _ := os.Hostname()
	return AppInfo{
		AppName:        cfg.AppName,
		AppID:          cfg.AppID,
		AppVersion:     s.k.AppVersion,
		DataDir:        s.k.DataDir,
		PluginsDir:     s.k.PluginsDir,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		Hostname:       strings.TrimSpace(hostname),
		GoVersion:      runtime.Version(),
		LogLevel:       logLevel,
		BuiltinPlugins: append([]string(nil), cfg.BuiltinPlugins...),
		LockedPaths:    append([]string(nil), cfg.LockedPaths...),
		DBHealth:       health,
		Capabilities: AppCapabilities{
			BM25Retrieval:    true,
			HybridRetrieval:  true,
			Subagents:        true,
			BackgroundJobs:   true,
			MemoryStaging:    true,
			EncryptedBundles: true,
		},
	}
}

// GetEffectiveConfig returns a cloned snapshot of the active EffectiveConfig.
func (s *AppService) GetEffectiveConfig() *config.EffectiveConfig {
	return s.k.Config.Current().Clone()
}

// UpdateConfig validates against enterprise locks, persists user overrides, and hot-reloads live config.
func (s *AppService) UpdateConfig(ctx context.Context, patch map[string]any) (*config.EffectiveConfig, error) {
	if patch == nil {
		return nil, errors.New("config patch must not be nil")
	}
	return s.k.Config.Update(defaultCtx(ctx), patch)
}

// PickDirectories invokes the host OS file chooser (Finder on macOS / GTK on Linux)
// to select one or more workspace directories.
func (s *AppService) PickDirectories(ctx context.Context, title string, multiple bool) ([]string, error) {
	paths, err := s.k.PickDirectories(defaultCtx(ctx), title, multiple)
	if err != nil {
		return nil, err
	}
	if paths == nil {
		return []string{}, nil
	}
	return paths, nil
}

// PickFiles invokes the host OS file chooser to select one or more local files to attach.
func (s *AppService) PickFiles(ctx context.Context, title string, multiple bool) ([]string, error) {
	paths, err := s.k.PickFiles(defaultCtx(ctx), title, multiple)
	if err != nil {
		return nil, err
	}
	if paths == nil {
		return []string{}, nil
	}
	return paths, nil
}

// HasSaveFileDialog reports whether a native OS save-file dialog is available.
func (s *AppService) HasSaveFileDialog() bool {
	return s.k.HasSaveFilePicker()
}

// PickSaveFile opens the native OS save-file dialog and returns the selected destination path ("" if cancelled).
func (s *AppService) PickSaveFile(ctx context.Context, title, defaultFilename string) (string, error) {
	return s.k.PickSaveFile(defaultCtx(ctx), title, defaultFilename)
}

// SaveExportFile opens the native OS save-file dialog and writes data to the selected file path.
func (s *AppService) SaveExportFile(ctx context.Context, title, defaultFilename string, data []byte) (string, bool, error) {
	destPath, err := s.k.PickSaveFile(defaultCtx(ctx), title, defaultFilename)
	if err != nil {
		return "", false, err
	}
	destPath = strings.TrimSpace(destPath)
	if destPath == "" {
		return "", true, nil
	}
	if dir := filepath.Dir(destPath); dir != "" && dir != "." {
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return "", false, mkErr
		}
	}
	if err := os.WriteFile(destPath, data, 0o600); err != nil {
		return "", false, err
	}
	return destPath, false, nil
}

// SetWindowTheme syncs the native desktop window appearance/background with the UI theme.
func (s *AppService) SetWindowTheme(theme string) {
	s.k.ApplyWindowTheme(theme)
}

func (s *AppService) ToggleWindowMaximize() {
	s.k.ToggleWindowMaximize()
}

func (s *AppService) DispatchTrayAction(action, target string) {
	s.k.DispatchTrayAction(action, target)
}

func (s *AppService) OpenDevTools() bool {
	return s.k.OpenDevTools()
}

// ---------------------------------------------------------------------------
// 2. WorkspaceService
// ---------------------------------------------------------------------------

// WorkspaceService exposes Multi-root Workspace CRUD and memory/path configuration.
type WorkspaceService struct {
	k *Kernel
}

// NewWorkspaceService creates a WorkspaceService bound to k.
func NewWorkspaceService(k *Kernel) *WorkspaceService {
	return &WorkspaceService{k: k}
}

func (s *WorkspaceService) Create(ctx context.Context, name, description string, paths []string) (*sdk.Workspace, error) {
	return s.k.Workspaces.Create(defaultCtx(ctx), name, description, paths)
}

func (s *WorkspaceService) Get(ctx context.Context, id string) (*sdk.Workspace, error) {
	return s.k.Workspaces.Get(defaultCtx(ctx), id)
}

func (s *WorkspaceService) List(ctx context.Context) ([]sdk.Workspace, error) {
	return s.k.Workspaces.List(defaultCtx(ctx))
}

func (s *WorkspaceService) Reorder(ctx context.Context, orderedIDs []string) ([]sdk.Workspace, error) {
	return s.k.Workspaces.Reorder(defaultCtx(ctx), orderedIDs)
}

func (s *WorkspaceService) Update(ctx context.Context, id, name, description string) (*sdk.Workspace, error) {
	return s.k.Workspaces.Update(defaultCtx(ctx), id, name, description)
}

func (s *WorkspaceService) SetMemoryConfig(ctx context.Context, id string, enabled bool, storageMode sdk.MemoryStorageMode) (*sdk.Workspace, error) {
	return s.k.Workspaces.SetMemoryConfig(defaultCtx(ctx), id, enabled, storageMode)
}

func (s *WorkspaceService) AddPath(ctx context.Context, workspaceID, rawPath string, readonly bool) (*sdk.WorkspacePath, error) {
	return s.k.Workspaces.AddPath(defaultCtx(ctx), workspaceID, rawPath, readonly)
}

func (s *WorkspaceService) RemovePath(ctx context.Context, workspaceID, pathID string) error {
	return s.k.Workspaces.RemovePath(defaultCtx(ctx), workspaceID, pathID)
}

func (s *WorkspaceService) SetPathReadonly(ctx context.Context, workspaceID, pathID string, readonly bool) error {
	return s.k.Workspaces.SetPathReadonly(defaultCtx(ctx), workspaceID, pathID, readonly)
}

func (s *WorkspaceService) Delete(ctx context.Context, id string) error {
	ctx = defaultCtx(ctx)
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: workspace %s", sdk.ErrNotFound, id)
	}

	// 1. Collect all sessions belonging to this workspace so active runs can be stopped cleanly.
	var sessionIDs []string
	if s.k.DB != nil {
		if rows, err := s.k.DB.Reader().QueryContext(ctx, `SELECT id FROM sessions WHERE workspace_id = ?`, id); err == nil {
			for rows.Next() {
				var sid string
				if scanErr := rows.Scan(&sid); scanErr == nil && strings.TrimSpace(sid) != "" {
					sessionIDs = append(sessionIDs, sid)
				}
			}
			_ = rows.Close()
		}
	}

	// 2. Cancel running sessions / active jobs / pending approvals owned by this workspace.
	if s.k.Scheduler != nil {
		for _, sid := range sessionIDs {
			_ = s.k.Scheduler.CancelSession(ctx, sid)
		}
	}

	// 3. Disconnect any live workspace-scoped MCP servers.
	if s.k.MCP != nil {
		if servers, err := s.k.MCP.ListServers(ctx, "workspace", id); err == nil {
			for _, srv := range servers {
				_ = s.k.MCP.DisconnectServer(srv.ID)
			}
		}
	}

	// 4. Close any embedded terminals scoped to this workspace.
	if s.k.Terminals != nil {
		for _, term := range s.k.Terminals.List(false) {
			if term.WorkspaceID == id {
				_ = s.k.Terminals.CloseSession(term.ID)
			}
		}
	}

	// 5. Atomically delete workspace, all its sessions (+ cascaded events/approvals/jobs/bindings),
	//    workspace-scoped memory chunks/candidates, skill/tool states, provenance, and scheduled tasks.
	if err := s.k.Workspaces.Delete(ctx, id); err != nil {
		return err
	}

	// 6. Evict in-memory caches so runtime state stays strictly consistent with SQLite.
	if s.k.Tools != nil {
		s.k.Tools.ClearWorkspaceOverrides(id)
	}
	if s.k.Retriever != nil {
		s.k.Retriever.EvictWorkspace(id)
	}

	// 7. Clean up app-internal directories for this workspace & its deleted sessions
	//    (never touching user's local mounted project directories).
	if dataDir := strings.TrimSpace(s.k.DataDir); dataDir != "" {
		if !strings.ContainsAny(id, `/\`) && id != "." && id != ".." {
			_ = os.RemoveAll(filepath.Join(dataDir, "memory", "workspaces", id))
		}
		for _, sid := range sessionIDs {
			safeSID := sanitizeAttachmentFilename(sid, "")
			if safeSID != "" && safeSID != "shared" && safeSID != "dropped" && !strings.ContainsAny(safeSID, `/\`) {
				_ = os.RemoveAll(filepath.Join(dataDir, "attachments", safeSID))
			}
		}
	}

	// 8. Notify live SSE subscribers so sessions & schedules views stay in sync.
	if s.k.Bus != nil {
		for _, sid := range sessionIDs {
			s.k.Bus.Publish(session.BusEvent{
				Type:      session.BusEventSessionUpdated,
				SessionID: sid,
				Payload: map[string]any{
					"deleted":      true,
					"workspace_id": id,
				},
			})
		}
	}
	return nil
}

// OpenFolder opens the primary mounted directory of the workspace in the host OS file manager
// (Finder on macOS, xdg-open on Linux, Explorer on Windows).
func (s *WorkspaceService) OpenFolder(ctx context.Context, id string) (string, error) {
	return s.OpenFolderPath(ctx, id, "")
}

// OpenFolderPath opens a specific mounted directory (by pathID) or the primary directory if pathID is empty.
func (s *WorkspaceService) OpenFolderPath(ctx context.Context, id, pathID string) (string, error) {
	ws, err := s.k.Workspaces.Get(defaultCtx(ctx), id)
	if err != nil {
		return "", err
	}
	if len(ws.Paths) == 0 {
		return "", errors.New("workspace has no mounted directories")
	}
	pathID = strings.TrimSpace(pathID)
	var target string
	if pathID != "" {
		found := false
		for _, wp := range ws.Paths {
			if wp.ID == pathID {
				found = true
				p := strings.TrimSpace(wp.Path)
				if info, statErr := os.Stat(p); statErr == nil && info.IsDir() {
					target = p
				} else {
					return "", fmt.Errorf("workspace directory does not exist: %s", p)
				}
				break
			}
		}
		if !found {
			return "", fmt.Errorf("%w: workspace path %s", sdk.ErrNotFound, pathID)
		}
	} else {
		for _, wp := range ws.Paths {
			p := strings.TrimSpace(wp.Path)
			if p == "" {
				continue
			}
			if info, statErr := os.Stat(p); statErr == nil && info.IsDir() {
				target = p
				break
			}
		}
		if target == "" {
			return "", fmt.Errorf("workspace directory does not exist: %s", ws.Paths[0].Path)
		}
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("explorer", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("open workspace folder: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return target, nil
}

// ---------------------------------------------------------------------------
// TerminalService
// ---------------------------------------------------------------------------

// TerminalService manages embedded multi-tab interactive terminals.
type TerminalService struct {
	k *Kernel
}

// NewTerminalService creates a TerminalService bound to k.
func NewTerminalService(k *Kernel) *TerminalService {
	return &TerminalService{k: k}
}

func (s *TerminalService) List(includeOutput bool) []terminal.SessionMeta {
	if s.k.Terminals == nil {
		return []terminal.SessionMeta{}
	}
	return s.k.Terminals.List(includeOutput)
}

func (s *TerminalService) Get(id string) (*terminal.SessionMeta, error) {
	if s.k.Terminals == nil {
		return nil, errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Get(id)
}

func (s *TerminalService) Create(ctx context.Context, in terminal.CreateInput) (*terminal.SessionMeta, error) {
	if s.k.Terminals == nil {
		return nil, errors.New("terminal manager not initialized")
	}
	if strings.TrimSpace(in.Cwd) == "" && strings.TrimSpace(in.WorkspaceID) != "" && s.k.Workspaces != nil {
		if ws, err := s.k.Workspaces.Get(defaultCtx(ctx), strings.TrimSpace(in.WorkspaceID)); err == nil && ws != nil && len(ws.Paths) > 0 {
			in.Cwd = ws.Paths[0].Path
		}
	}
	return s.k.Terminals.Create(in)
}

func (s *TerminalService) Write(id, data string) error {
	if s.k.Terminals == nil {
		return errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Write(id, data)
}

func (s *TerminalService) Resize(id string, cols, rows int) error {
	if s.k.Terminals == nil {
		return errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Resize(id, cols, rows)
}

func (s *TerminalService) Complete(id, line string) (*terminal.CompletionResult, error) {
	if s.k.Terminals == nil {
		return nil, errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Complete(id, line)
}

func (s *TerminalService) Interrupt(id string) error {
	if s.k.Terminals == nil {
		return errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Interrupt(id)
}

func (s *TerminalService) Clear(id string) error {
	if s.k.Terminals == nil {
		return errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.Clear(id)
}

func (s *TerminalService) Close(id string) error {
	if s.k.Terminals == nil {
		return errors.New("terminal manager not initialized")
	}
	return s.k.Terminals.CloseSession(id)
}

// ---------------------------------------------------------------------------
// 3. SessionService
// ---------------------------------------------------------------------------

// SendMessageResult summarizes the outcome of sending a chat message or slash command from the UI.
type SendMessageResult struct {
	SessionID     string `json:"session_id"`
	HandledAsCmd  bool   `json:"handled_as_cmd,omitempty"`
	ReplyText     string `json:"reply_text,omitempty"`
	ExportFormat  string `json:"export_format,omitempty"`
	ExportContent string `json:"export_content,omitempty"`
}

// SessionService exposes session lifecycle, messaging/slash commands, prompt inspection, and export.
type SessionService struct {
	k        *Kernel
	runtimes *RuntimeService
}

// NewSessionService creates a SessionService bound to k.
func NewSessionService(k *Kernel) *SessionService {
	return &SessionService{k: k}
}

func (s *SessionService) Create(ctx context.Context, in session.CreateSessionInput) (*sdk.Session, error) {
	ctx = defaultCtx(ctx)
	if rtID := strings.TrimSpace(in.RuntimeID); rtID != "" && rtID != sdk.DefaultRuntimeID && s.k.DB != nil {
		cfg, err := s.k.DB.GetRuntime(ctx, rtID)
		if err != nil {
			return nil, err
		}
		if !cfg.Enabled {
			return nil, fmt.Errorf("runtime %q is disabled", cfg.ID)
		}
	}
	return s.k.Sessions.CreateSession(ctx, in)
}

func (s *SessionService) Get(ctx context.Context, id string) (*sdk.Session, error) {
	return s.k.Sessions.GetSession(defaultCtx(ctx), id)
}

func (s *SessionService) List(ctx context.Context, filter session.ListSessionsFilter) ([]sdk.Session, error) {
	return s.k.Sessions.ListSessions(defaultCtx(ctx), filter)
}

func (s *SessionService) ListChildSessions(ctx context.Context, parentSessionID string) ([]sdk.Session, error) {
	return s.k.Sessions.ListChildSessions(defaultCtx(ctx), parentSessionID)
}

func (s *SessionService) UpdateTitle(ctx context.Context, id, title string) error {
	return s.k.Sessions.UpdateTitle(defaultCtx(ctx), id, title)
}

func (s *SessionService) SetIncognito(ctx context.Context, id string, incognito bool) error {
	return s.k.Sessions.SetIncognito(defaultCtx(ctx), id, incognito)
}

func (s *SessionService) SetModelOverride(ctx context.Context, id, modelOverride string) error {
	return s.k.Sessions.SetModelOverride(defaultCtx(ctx), id, modelOverride)
}

func (s *SessionService) SetThinkingEffort(ctx context.Context, id, thinkingEffort string) error {
	return s.k.Sessions.SetThinkingEffort(defaultCtx(ctx), id, thinkingEffort)
}

func (s *SessionService) SetModelAndThinkingEffort(ctx context.Context, id, modelOverride, thinkingEffort string) error {
	return s.k.Sessions.SetModelAndThinkingEffort(defaultCtx(ctx), id, modelOverride, thinkingEffort)
}

func (s *SessionService) SetApprovalPolicy(ctx context.Context, id string, policy sdk.SessionApprovalPolicy) error {
	return s.k.Sessions.SetApprovalPolicy(defaultCtx(ctx), id, policy)
}

func (s *SessionService) SetRuntimeID(ctx context.Context, id, runtimeID string) error {
	ctx = defaultCtx(ctx)
	runtimeID = strings.TrimSpace(runtimeID)
	if runtimeID == "" {
		runtimeID = sdk.DefaultRuntimeID
	}
	if runtimeID != sdk.DefaultRuntimeID && s.k.DB != nil {
		cfg, err := s.k.DB.GetRuntime(ctx, runtimeID)
		if err != nil {
			return err
		}
		if !cfg.Enabled {
			return fmt.Errorf("runtime %q is disabled", cfg.ID)
		}
	}
	if s.k.Runtimes != nil {
		s.k.Runtimes.CloseSession(ctx, id)
	}
	if err := s.k.Sessions.SetRuntimeID(ctx, id, runtimeID); err != nil {
		return err
	}
	if s.k.LANRooms != nil {
		s.k.LANRooms.RefreshLocalPeerCard(ctx, id)
	}
	return nil
}

func (s *SessionService) SetPinned(ctx context.Context, id string, pinned bool) error {
	return s.k.Sessions.SetPinned(defaultCtx(ctx), id, pinned)
}

func (s *SessionService) Search(ctx context.Context, query string, limit int) ([]session.SessionSearchHit, error) {
	return s.k.Sessions.SearchSessions(defaultCtx(ctx), query, limit)
}

func (s *SessionService) UpgradeToTask(ctx context.Context, sessionID, workspaceID string) (*sdk.Session, error) {
	return s.k.Sessions.UpgradeToTask(defaultCtx(ctx), sessionID, workspaceID)
}

func (s *SessionService) Fork(ctx context.Context, sourceSessionID, upToEventID, title string) (*sdk.Session, error) {
	ctx = defaultCtx(ctx)
	source, err := s.k.Sessions.GetSession(ctx, sourceSessionID)
	if err != nil {
		return nil, err
	}
	isTailFork, tailErr := s.k.Sessions.IsTailConversationalEvent(ctx, sourceSessionID, upToEventID)
	if tailErr != nil {
		isTailFork = false
	}

	forked, err := s.k.Sessions.ForkSession(ctx, sourceSessionID, upToEventID, title)
	if err != nil {
		return nil, err
	}

	// Best-effort native ACP `session/fork` when forking at the conversational tail of an external
	// ACP session. Any unsupported runtime, midpoint fork, error, or colliding sessionId falls back
	// transparently to Owl's `<prior_conversation_history>` handoff with external_session_id == "".
	sourceExtID := strings.TrimSpace(source.ExternalSessionID)
	if isTailFork &&
		forked.RuntimeID != "" &&
		forked.RuntimeID != sdk.DefaultRuntimeID &&
		sourceExtID != "" &&
		s.k.Runtimes != nil &&
		s.k.Scheduler != nil {
		s.tryNativeExternalFork(ctx, source, forked)
	}
	return forked, nil
}

func (s *SessionService) tryNativeExternalFork(ctx context.Context, source, forked *sdk.Session) {
	rt, err := s.k.Runtimes.Get(ctx, forked.RuntimeID)
	if err != nil || rt == nil || rt.Kind() == sdk.RuntimeKindNative {
		return
	}
	forkable, ok := rt.(sdk.ForkableRuntime)
	if !ok {
		return
	}
	if cp, hasCache := rt.(sdk.CachedCapabilitiesProvider); hasCache {
		if caps, cached := cp.CachedCapabilities(); cached && !caps.SupportsForkSession {
			return
		}
	}

	spec, err := s.k.Scheduler.BuildRuntimeSessionSpec(ctx, forked)
	if err != nil {
		return
	}
	forkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	newExtID, err := forkable.ForkSession(forkCtx, source.ID, strings.TrimSpace(source.ExternalSessionID), spec)
	if err != nil {
		if s.k.Logging != nil {
			s.k.Logging.ForContext(ctx, "kernel").Debug("native ACP session/fork unavailable; using handoff fallback",
				slog.String("runtime_id", forked.RuntimeID),
				slog.String("source_session_id", source.ID),
				slog.String("forked_session_id", forked.ID),
				slog.String("error", err.Error()),
			)
		}
		return
	}
	newExtID = strings.TrimSpace(newExtID)
	if newExtID == "" || newExtID == strings.TrimSpace(source.ExternalSessionID) {
		return
	}

	collides, err := s.k.Sessions.HasOtherSessionWithExternalID(ctx, forked.ID, forked.RuntimeID, newExtID)
	if err != nil || collides {
		if s.k.Logging != nil {
			s.k.Logging.ForContext(ctx, "kernel").Warn("native ACP session/fork returned colliding external_session_id; falling back to isolated handoff",
				slog.String("runtime_id", forked.RuntimeID),
				slog.String("forked_session_id", forked.ID),
				slog.String("external_session_id", newExtID),
			)
		}
		_ = rt.Close(ctx, forked.ID)
		return
	}

	if err := s.k.Sessions.SetExternalSessionID(ctx, forked.ID, newExtID); err != nil {
		return
	}
	forked.ExternalSessionID = newExtID
}

func (s *SessionService) Rewind(ctx context.Context, sessionID, userEventID string) (*session.RewindResult, error) {
	ctx = defaultCtx(ctx)
	res, err := s.k.Scheduler.RewindSession(ctx, sessionID, userEventID)
	if err == nil && s.k.Runtimes != nil {
		s.k.Runtimes.CloseSession(ctx, sessionID)
	}
	return res, err
}

func (s *SessionService) Delete(ctx context.Context, id string) error {
	ctx = defaultCtx(ctx)
	sess, err := s.k.Sessions.GetSession(ctx, id)
	if err != nil {
		return err
	}

	// Collect this session plus any descendant subagent sessions so their runtimes
	// and <DataDir>/attachments/<sessionID> directories are cleaned up together.
	sessionIDs := s.collectSessionTreeIDs(ctx, id)

	if sess.Status == sdk.SessionStatusRunning {
		_ = s.k.Scheduler.CancelSession(ctx, id)
	}
	if s.k.Runtimes != nil {
		for _, sid := range sessionIDs {
			s.k.Runtimes.CloseSession(ctx, sid)
		}
	}
	if sess.SessionKind == "lan_group" && s.k.LANRooms != nil {
		if room, getErr := s.k.LANRooms.GetRoomBySessionID(ctx, id); getErr == nil && room != nil && room.Status == "active" {
			_, _ = s.k.LANRooms.LeaveRoom(ctx, room.RoomID)
		}
	}
	if err := s.k.Sessions.DeleteSession(ctx, id); err != nil {
		return err
	}

	if dataDir := strings.TrimSpace(s.k.DataDir); dataDir != "" {
		for _, sid := range sessionIDs {
			safeSID := sanitizeAttachmentFilename(sid, "")
			if safeSID != "" && safeSID != "shared" && safeSID != "dropped" && !strings.ContainsAny(safeSID, `/\`) {
				_ = os.RemoveAll(filepath.Join(dataDir, "attachments", safeSID))
			}
		}
	}
	return nil
}

func (s *SessionService) collectSessionTreeIDs(ctx context.Context, rootID string) []string {
	ids := []string{rootID}
	if s.k == nil || s.k.DB == nil {
		return ids
	}
	seen := map[string]struct{}{rootID: {}}
	queue := []string{rootID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rows, err := s.k.DB.Reader().QueryContext(ctx, `SELECT id FROM sessions WHERE parent_session_id = ?`, cur)
		if err != nil {
			continue
		}
		for rows.Next() {
			var childID string
			if scanErr := rows.Scan(&childID); scanErr == nil && childID != "" {
				if _, ok := seen[childID]; !ok {
					seen[childID] = struct{}{}
					ids = append(ids, childID)
					queue = append(queue, childID)
				}
			}
		}
		_ = rows.Close()
	}
	return ids
}

func (s *SessionService) ListEvents(ctx context.Context, sessionID string) ([]sdk.SessionEvent, error) {
	return s.k.Sessions.ListActiveBranchEvents(defaultCtx(ctx), sessionID)
}

// SendMessage routes user text through ChannelGateway / CommandRouter so built-in slash commands
// (/new, /bind, /export, /cancel, /status, /sessions, /switch, /help) work identically from the
// desktop input box and connected IM channels.
func (s *SessionService) SendMessage(ctx context.Context, sessionID, content string) (*SendMessageResult, error) {
	ctx = defaultCtx(ctx)
	sessionID = strings.TrimSpace(sessionID)
	if strings.TrimSpace(content) == "" {
		return nil, errors.New("session: message content must not be empty")
	}

	externalChatID := "desktop:default"
	var targetSess *sdk.Session
	if sessionID != "" {
		loaded, err := s.k.Sessions.GetSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		targetSess = loaded
		externalChatID = "desktop:" + sessionID
		if err := s.k.Gateway.BindChannel(ctx, session.DefaultChannelDesktop, externalChatID, sessionID, "local"); err != nil {
			return nil, err
		}
	}

	// If the user directly typed `/<skill-key> [prompt]` (and it's not a built-in slash command),
	// resolve active session skills so manual `/skill` typing works identically to selecting a skill chip.
	if rewritten, ok := s.maybeRewriteSlashSkill(ctx, targetSess, content); ok {
		content = rewritten
	}

	evt := sdk.ChannelEvent{
		ChannelID:      session.DefaultChannelDesktop,
		ExternalChatID: externalChatID,
		SenderID:       "local",
		Kind:           channel.EventKindMessage,
		Text:           content,
		Timestamp:      time.Now().UnixMilli(),
	}

	// Check built-in slash CommandRouter first so we can return structured command replies.
	if router := s.k.Gateway.Router(); router != nil {
		cmdRes, err := router.Handle(ctx, evt)
		if cmdRes.Handled {
			resSessID := strings.TrimSpace(cmdRes.SessionID)
			if resSessID == "" {
				resSessID = sessionID
			}
			// Also forward reply to any registered desktop ChannelAdapter for event listeners.
			if cmdRes.ReplyText != "" {
				if adapter, ok := s.k.Gateway.Adapter(session.DefaultChannelDesktop); ok && adapter != nil {
					var payloadRaw json.RawMessage
					if resSessID != "" || cmdRes.ExportFormat != "" || cmdRes.ExportContent != "" {
						if encoded, merr := json.Marshal(channel.CommandReplyPayload{
							SessionID:     resSessID,
							ExportFormat:  cmdRes.ExportFormat,
							ExportContent: cmdRes.ExportContent,
						}); merr == nil {
							payloadRaw = json.RawMessage(encoded)
						}
					}
					_ = adapter.SendMessage(ctx, sdk.OutboundMessage{
						ChannelID:      session.DefaultChannelDesktop,
						ExternalChatID: externalChatID,
						SessionID:      resSessID,
						EventType:      channel.OutboundEventCommandReply,
						Text:           cmdRes.ReplyText,
						Payload:        payloadRaw,
					})
				}
			}
			return &SendMessageResult{
				SessionID:     resSessID,
				HandledAsCmd:  true,
				ReplyText:     cmdRes.ReplyText,
				ExportFormat:  cmdRes.ExportFormat,
				ExportContent: cmdRes.ExportContent,
			}, err
		}
		if err != nil {
			return nil, err
		}
	}

	// Regular user prompt: route through ChannelGateway so channel bindings stay synchronized.
	if err := s.k.Gateway.HandleEvent(ctx, evt); err != nil {
		return nil, err
	}

	resolvedSessionID := sessionID
	if resolvedSessionID == "" {
		if b, err := s.k.Gateway.Bindings().Get(ctx, session.DefaultChannelDesktop, externalChatID); err == nil {
			resolvedSessionID = b.SessionID
		}
	}

	return &SendMessageResult{
		SessionID:    resolvedSessionID,
		HandledAsCmd: false,
	}, nil
}

func (s *SessionService) maybeRewriteSlashSkill(ctx context.Context, sess *sdk.Session, raw string) (string, bool) {
	if s.k.Skills == nil {
		return "", false
	}
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return "", false
	}
	// Split first token (whitespace or newline).
	idx := strings.IndexAny(trimmed, " \t\r\n")
	var token, rest string
	if idx < 0 {
		token = trimmed[1:]
	} else {
		token = trimmed[1:idx]
		rest = strings.TrimSpace(trimmed[idx+1:])
	}
	cmdLower := strings.ToLower(strings.TrimSpace(token))
	if cmdLower == "" {
		return "", false
	}
	// Never shadow built-in slash commands.
	switch cmdLower {
	case "help", "new", "sessions", "switch", "bind", "export", "compact", "cancel", "status":
		return "", false
	}

	// On external ACP runtimes, never shadow a native slash command advertised by the active ACP agent.
	if sess != nil {
		rtID := strings.TrimSpace(sess.RuntimeID)
		if rtID != "" && rtID != sdk.DefaultRuntimeID && s.runtimes != nil {
			if view, err := s.runtimes.Get(ctx, rtID); err == nil && view != nil && view.Capabilities != nil {
				for _, cmd := range view.Capabilities.AvailableCommands {
					if strings.EqualFold(strings.TrimSpace(cmd.Name), cmdLower) {
						return "", false
					}
				}
			}
		}
	}

	mode := sdk.SessionModeChat
	var ws *sdk.Workspace
	if sess != nil {
		mode = sess.Mode
		if sess.Mode == sdk.SessionModeTask && strings.TrimSpace(sess.WorkspaceID) != "" && s.k.Workspaces != nil {
			if loaded, err := s.k.Workspaces.Get(ctx, sess.WorkspaceID); err == nil {
				ws = loaded
			}
		}
	}
	rec, err := s.k.Skills.ResolveForSession(ctx, token, mode, ws)
	if err != nil || rec == nil {
		return "", false
	}
	label := rec.Key
	if strings.TrimSpace(rec.Name) != "" && rec.Name != rec.Key {
		label = rec.Key + " | " + rec.Name
	}
	if rest == "" {
		return fmt.Sprintf("[Skill: %s]\n\n请按照该技能的指引协助我处理当前任务。", label), true
	}
	return fmt.Sprintf("[Skill: %s]\n\n%s", label, rest), true
}

func (s *SessionService) Cancel(ctx context.Context, sessionID string) error {
	return s.k.Scheduler.CancelSession(defaultCtx(ctx), sessionID)
}

func (s *SessionService) PreviewSystemPrompt(ctx context.Context, sessionID string) (*memory.ComposedPrompt, error) {
	return s.k.Scheduler.PreviewSystemPrompt(defaultCtx(ctx), sessionID)
}

func (s *SessionService) GetStats(ctx context.Context, sessionID string) (*session.SessionStats, error) {
	return s.k.Scheduler.GetSessionStats(defaultCtx(ctx), sessionID)
}

func (s *SessionService) ExportJSONL(ctx context.Context, sessionID string) (string, error) {
	var buf bytes.Buffer
	if err := s.k.Sessions.ExportJSONL(defaultCtx(ctx), sessionID, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *SessionService) ExportMarkdown(ctx context.Context, sessionID string) (string, error) {
	var buf bytes.Buffer
	if err := s.k.Sessions.ExportMarkdown(defaultCtx(ctx), sessionID, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// ---------------------------------------------------------------------------
// 4. ApprovalService
// ---------------------------------------------------------------------------

// ApprovalService exposes pending HITL approval inspection and restart-safe resolution.
type ApprovalService struct {
	k *Kernel
}

// NewApprovalService creates an ApprovalService bound to k.
func NewApprovalService(k *Kernel) *ApprovalService {
	return &ApprovalService{k: k}
}

func (s *ApprovalService) ListPending(ctx context.Context, sessionID string) ([]approval.ApprovalRecord, error) {
	return s.k.Approvals.ListPending(defaultCtx(ctx), sessionID)
}

func (s *ApprovalService) Get(ctx context.Context, id string) (*approval.ApprovalRecord, error) {
	return s.k.Approvals.Get(defaultCtx(ctx), id)
}

// Resolve atomically approves or rejects a pending approval ticket and resumes execution via Scheduler.
func (s *ApprovalService) Resolve(ctx context.Context, in approval.ResolveInput) (*approval.ApprovalRecord, error) {
	ctx = defaultCtx(ctx)
	if strings.TrimSpace(in.OperatorChannel) == "" {
		in.OperatorChannel = approval.ChannelDesktop
	}
	if strings.TrimSpace(in.OperatorID) == "" && in.OperatorChannel == approval.ChannelDesktop {
		in.OperatorID = "local"
	}

	var verify approval.OperatorVerifier
	if in.OperatorChannel != approval.ChannelDesktop {
		verify = func(vCtx context.Context, channelID, operatorID string) (bool, error) {
			adapter, ok := s.k.Gateway.Adapter(channelID)
			if !ok || adapter == nil {
				return false, nil
			}
			return adapter.VerifyOperator(vCtx, operatorID)
		}
	}

	return s.k.Scheduler.ResumeAfterApproval(ctx, in, verify)
}

// ---------------------------------------------------------------------------
// 5. JobService
// ---------------------------------------------------------------------------

// JobService exposes background job inspection, live log tails, notify mode toggles, and termination.
type JobService struct {
	k *Kernel
}

// NewJobService creates a JobService bound to k.
func NewJobService(k *Kernel) *JobService {
	return &JobService{k: k}
}

func (s *JobService) ListBySession(ctx context.Context, sessionID string) ([]sdk.BackgroundJob, error) {
	return s.k.Jobs.ListBySession(defaultCtx(ctx), sessionID)
}

func (s *JobService) Get(ctx context.Context, jobID string) (*sdk.BackgroundJob, error) {
	return s.k.Jobs.Get(defaultCtx(ctx), jobID)
}

func (s *JobService) ReadLogTail(ctx context.Context, jobID string, maxBytes int) (string, error) {
	return s.k.Jobs.ReadLogTail(defaultCtx(ctx), jobID, maxBytes)
}

func (s *JobService) SetNotifyMode(ctx context.Context, jobID, notifyMode string) error {
	return s.k.Jobs.SetNotifyMode(defaultCtx(ctx), jobID, notifyMode)
}

func (s *JobService) Kill(ctx context.Context, jobID string) error {
	return s.k.Jobs.Kill(defaultCtx(ctx), jobID)
}

func (s *JobService) DecidePromotion(jobID, action string, extendSec int) error {
	return s.k.Jobs.DecidePromotion(jobID, action, extendSec)
}

// ---------------------------------------------------------------------------
// 6. MemoryService
// ---------------------------------------------------------------------------

// MemoryService exposes file-native L0/L1/L2 memory editing, Staging Inbox governance, and retrieval.
type MemoryService struct {
	k *Kernel
}

// NewMemoryService creates a MemoryService bound to k.
func NewMemoryService(k *Kernel) *MemoryService {
	return &MemoryService{k: k}
}

func (s *MemoryService) resolveScopeWorkspace(ctx context.Context, scope, workspaceID string) (string, *sdk.Workspace, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		if strings.TrimSpace(workspaceID) != "" {
			scope = memory.ScopeWorkspace
		} else {
			scope = memory.ScopeGlobal
		}
	}
	if scope == memory.ScopeWorkspace {
		wsID := strings.TrimSpace(workspaceID)
		if wsID == "" {
			return "", nil, errors.New("memory: workspace_id is required for workspace scope")
		}
		ws, err := s.k.Workspaces.Get(ctx, wsID)
		if err != nil {
			return "", nil, err
		}
		return scope, ws, nil
	}
	return scope, nil, nil
}

func parseOptionalDate(dateStr string) (time.Time, error) {
	dateStr = strings.TrimSpace(dateStr)
	if dateStr == "" {
		return time.Time{}, nil
	}
	if dt, err := time.ParseInLocation(dailyDateLayout, dateStr, time.Local); err == nil {
		return dt, nil
	}
	if dt, err := time.Parse(time.RFC3339, dateStr); err == nil {
		return dt, nil
	}
	return time.Time{}, fmt.Errorf("memory: invalid date %q (expected YYYY-MM-DD)", dateStr)
}

func (s *MemoryService) ReadGlobalAgents() (string, error) {
	return s.k.Memory.ReadGlobalAgents()
}

func (s *MemoryService) SaveGlobalAgents(content string) error {
	return s.k.Memory.SaveGlobalAgents(content)
}

func (s *MemoryService) ReadCoreMemory(ctx context.Context, scope, workspaceID string) (string, error) {
	ctx = defaultCtx(ctx)
	resolvedScope, ws, err := s.resolveScopeWorkspace(ctx, scope, workspaceID)
	if err != nil {
		return "", err
	}
	return s.k.Memory.ReadCoreMemory(resolvedScope, ws)
}

func (s *MemoryService) SaveCoreMemory(ctx context.Context, scope, workspaceID, content string) error {
	ctx = defaultCtx(ctx)
	resolvedScope, ws, err := s.resolveScopeWorkspace(ctx, scope, workspaceID)
	if err != nil {
		return err
	}
	return s.k.Memory.SaveCoreMemory(ctx, resolvedScope, ws, content)
}

func (s *MemoryService) ReadDailyNote(ctx context.Context, scope, workspaceID, dateStr string) (string, error) {
	ctx = defaultCtx(ctx)
	resolvedScope, ws, err := s.resolveScopeWorkspace(ctx, scope, workspaceID)
	if err != nil {
		return "", err
	}
	dt, err := parseOptionalDate(dateStr)
	if err != nil {
		return "", err
	}
	return s.k.Memory.ReadDailyNote(resolvedScope, ws, dt)
}

func (s *MemoryService) AppendDailyNote(ctx context.Context, scope, workspaceID, dateStr, entry string) error {
	ctx = defaultCtx(ctx)
	resolvedScope, ws, err := s.resolveScopeWorkspace(ctx, scope, workspaceID)
	if err != nil {
		return err
	}
	dt, err := parseOptionalDate(dateStr)
	if err != nil {
		return err
	}
	return s.k.Memory.AppendDailyNote(ctx, resolvedScope, ws, dt, entry)
}

func (s *MemoryService) ListCandidates(ctx context.Context, status string) ([]sdk.MemoryCandidate, error) {
	return s.k.Memory.ListCandidates(defaultCtx(ctx), strings.TrimSpace(status))
}

// AcceptCandidate approves a pending Staging Inbox candidate, automatically loading the target
// Workspace when the candidate is workspace-scoped.
func (s *MemoryService) AcceptCandidate(ctx context.Context, id, editedContent string) error {
	ctx = defaultCtx(ctx)
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty candidate id", sdk.ErrNotFound)
	}

	var (
		scope string
		wsID  sql.NullString
	)
	err := s.k.DB.Reader().QueryRowContext(ctx, `
		SELECT scope, workspace_id FROM memory_candidates WHERE id = ?
	`, id).Scan(&scope, &wsID)
	if errors.Is(err, sql.ErrNoRows) {
		return sdk.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("memory: lookup candidate %s: %w", id, err)
	}

	var ws *sdk.Workspace
	if scope == memory.ScopeWorkspace && strings.TrimSpace(wsID.String) != "" {
		ws, err = s.k.Workspaces.Get(ctx, wsID.String)
		if err != nil {
			return err
		}
	}

	return s.k.Memory.AcceptCandidate(ctx, id, editedContent, ws)
}

func (s *MemoryService) RejectCandidate(ctx context.Context, id string) error {
	return s.k.Memory.RejectCandidate(defaultCtx(ctx), strings.TrimSpace(id))
}

func (s *MemoryService) ArchiveExpired(ctx context.Context, scope, workspaceID string) ([]string, error) {
	ctx = defaultCtx(ctx)
	resolvedScope, ws, err := s.resolveScopeWorkspace(ctx, scope, workspaceID)
	if err != nil {
		return nil, err
	}
	return s.k.Memory.ArchiveExpiredDailyNotes(ctx, resolvedScope, ws, time.Time{})
}

func (s *MemoryService) EstimateTokens(text string) int {
	return s.k.Memory.EstimateTokens(text)
}

func (s *MemoryService) Search(ctx context.Context, q sdk.SearchQuery) ([]sdk.SearchHit, error) {
	return s.k.Retriever.Search(defaultCtx(ctx), q)
}

// ---------------------------------------------------------------------------
// 7. ModelService
// ---------------------------------------------------------------------------

// ModelProviderView exposes provider configuration with a UI-safe masked API key preview.
// Plaintext credentials are NEVER returned to callers.
type ModelProviderView struct {
	config.ModelProviderConfig
	HasAPIKey    bool   `json:"has_api_key"`
	APIKeyMasked string `json:"api_key_masked,omitempty"`
}

// ProviderTestResult reports connectivity and discovered models for a provider.
type ProviderTestResult struct {
	ProviderID string          `json:"provider_id"`
	OK         bool            `json:"ok"`
	LatencyMs  int64           `json:"latency_ms"`
	Models     []sdk.ModelMeta `json:"models,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// ModelService manages model providers, role bindings, OS Keychain API keys, and connectivity checks.
type ModelService struct {
	k *Kernel
}

// NewModelService creates a ModelService bound to k.
func NewModelService(k *Kernel) *ModelService {
	return &ModelService{k: k}
}

// ListProviders returns all configured providers enriched with masked key indicators (never plaintext).
func (s *ModelService) ListProviders() []ModelProviderView {
	cfg := s.k.Config.Current()
	out := make([]ModelProviderView, 0, len(cfg.Models.Providers))
	for _, p := range cfg.Models.Providers {
		view := ModelProviderView{ModelProviderConfig: p}
		if s.k.Secrets != nil {
			if raw, err := s.k.Secrets.Get(storage.ProviderAPIKeyName(p.ID)); err == nil && strings.TrimSpace(raw) != "" {
				view.HasAPIKey = true
				view.APIKeyMasked = storage.MaskSecret(raw)
			}
		}
		out = append(out, view)
	}
	return out
}

// SaveProvider creates or updates a model provider in EffectiveConfig and hot-reloads immediately.
func (s *ModelService) SaveProvider(ctx context.Context, p config.ModelProviderConfig) (*config.EffectiveConfig, error) {
	ctx = defaultCtx(ctx)
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		return nil, errors.New("models: provider id must not be empty")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		p.Name = p.ID
	}
	p.Protocol = strings.TrimSpace(p.Protocol)
	if p.Protocol == "" {
		p.Protocol = "openai_compatible"
	}
	p.BaseURL = strings.TrimSpace(p.BaseURL)

	s.k.modelCfgMu.Lock()
	defer s.k.modelCfgMu.Unlock()

	cfg := s.k.Config.Current().Clone()
	if p.BaseURL == "" {
		p.BaseURL = strings.TrimSpace(cfg.Models.DefaultBaseURL)
	}
	if p.BaseURL == "" {
		return nil, errors.New("models: provider base_url must not be empty")
	}

	updated := make([]config.ModelProviderConfig, len(cfg.Models.Providers))
	copy(updated, cfg.Models.Providers)

	found := false
	for i := range updated {
		if updated[i].ID == p.ID {
			updated[i] = p
			found = true
			break
		}
	}
	if !found {
		if !cfg.Models.AllowCustomProviders {
			return nil, fmt.Errorf("%w: custom model providers are disabled", sdk.ErrConfigLocked)
		}
		updated = append(updated, p)
	}

	eff, err := s.k.Config.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": updated,
		},
	})
	if err != nil {
		return nil, err
	}
	s.k.evictProvider(p.ID)
	return eff, nil
}

// DeleteProvider removes a provider from EffectiveConfig, evicts its cached client, and removes its API key.
func (s *ModelService) DeleteProvider(ctx context.Context, providerID string) (*config.EffectiveConfig, error) {
	ctx = defaultCtx(ctx)
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return nil, fmt.Errorf("%w: empty provider id", sdk.ErrNotFound)
	}

	s.k.modelCfgMu.Lock()
	defer s.k.modelCfgMu.Unlock()

	cfg := s.k.Config.Current().Clone()
	next := make([]config.ModelProviderConfig, 0, len(cfg.Models.Providers))
	found := false
	for _, p := range cfg.Models.Providers {
		if p.ID == providerID {
			found = true
			continue
		}
		next = append(next, p)
	}
	if !found {
		return nil, fmt.Errorf("%w: provider %s", sdk.ErrNotFound, providerID)
	}

	eff, err := s.k.Config.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": next,
		},
	})
	if err != nil {
		return nil, err
	}

	s.k.evictProvider(providerID)
	if s.k.Secrets != nil {
		_ = s.k.Secrets.Delete(storage.ProviderAPIKeyName(providerID))
	}
	return eff, nil
}

// SetProviderAPIKey persists an API key strictly inside SecretStore and returns only its masked form.
func (s *ModelService) SetProviderAPIKey(providerID, apiKey string) (string, error) {
	providerID = strings.TrimSpace(providerID)
	apiKey = strings.TrimSpace(apiKey)
	if providerID == "" {
		return "", errors.New("models: provider id must not be empty")
	}
	if apiKey == "" {
		return "", errors.New("models: api key must not be empty")
	}
	if s.k.Secrets == nil {
		return "", errors.New("models: secret store is not initialized")
	}
	if err := s.k.Secrets.Set(storage.ProviderAPIKeyName(providerID), apiKey); err != nil {
		return "", err
	}
	return storage.MaskSecret(apiKey), nil
}

// DeleteProviderAPIKey removes a provider's API key from SecretStore.
func (s *ModelService) DeleteProviderAPIKey(providerID string) error {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return errors.New("models: provider id must not be empty")
	}
	if s.k.Secrets == nil {
		return errors.New("models: secret store is not initialized")
	}
	return s.k.Secrets.Delete(storage.ProviderAPIKeyName(providerID))
}

// UpdateRoles updates primary/light/embedding model role bindings and hot-reloads immediately.
func (s *ModelService) UpdateRoles(ctx context.Context, roles config.ModelRoles) (*config.EffectiveConfig, error) {
	s.k.modelCfgMu.Lock()
	defer s.k.modelCfgMu.Unlock()

	return s.k.Config.Update(defaultCtx(ctx), map[string]any{
		"models": map[string]any{
			"roles": roles,
		},
	})
}

// FetchModelsInput carries optional unsaved credentials for immediate /models discovery
// across all supported protocols (openai_compatible, anthropic, gemini, ollama).
type FetchModelsInput struct {
	ProviderID   string            `json:"provider_id,omitempty"`
	Protocol     string            `json:"protocol,omitempty"`
	BaseURL      string            `json:"base_url"`
	APIKey       string            `json:"api_key,omitempty"`
	ProxyURL     string            `json:"proxy_url,omitempty"`
	ExtraHeaders map[string]string `json:"extra_headers,omitempty"`
}

// FetchModels queries the remote model catalog using either the provided unsaved APIKey
// or the saved SecretStore key for ProviderID across all 4 model protocols.
func (s *ModelService) FetchModels(ctx context.Context, in FetchModelsInput) ([]sdk.ModelMeta, error) {
	ctx = defaultCtx(ctx)
	cfg := s.k.Config.Current()
	pid := strings.TrimSpace(in.ProviderID)

	protocol := strings.TrimSpace(in.Protocol)
	baseURL := strings.TrimSpace(in.BaseURL)
	proxyURL := strings.TrimSpace(in.ProxyURL)
	extra := map[string]string{}
	if pid != "" {
		if existing, ok := findProviderConfig(cfg, pid); ok {
			if protocol == "" {
				protocol = existing.Protocol
			}
			if baseURL == "" {
				baseURL = existing.BaseURL
			}
			if proxyURL == "" {
				proxyURL = existing.ProxyURL
			}
			for k, v := range existing.ExtraHeaders {
				extra[k] = v
			}
		}
	}
	for k, v := range in.ExtraHeaders {
		extra[k] = v
	}
	protocol = agent.NormalizeProtocol(protocol)
	if baseURL == "" && protocol == agent.ProtocolOpenAICompatible && cfg != nil {
		baseURL = cfg.Models.DefaultBaseURL
	}
	if proxyURL == "" && cfg != nil {
		proxyURL = cfg.Models.ProxyURL
	}

	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" && pid != "" && s.k.Secrets != nil {
		if saved, err := s.k.Secrets.Get(storage.ProviderAPIKeyName(pid)); err == nil {
			apiKey = saved
		}
	}

	timeout := 15 * time.Second
	if cfg != nil && cfg.Runtime.LLMTimeoutSec > 0 && cfg.Runtime.LLMTimeoutSec < 15 {
		timeout = time.Duration(cfg.Runtime.LLMTimeoutSec) * time.Second
	}
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	models, err := agent.FetchModelsForProtocol(fetchCtx, protocol, baseURL, apiKey, proxyURL, extra)
	if err != nil {
		return nil, err
	}
	if models == nil {
		return []sdk.ModelMeta{}, nil
	}
	for i := range models {
		if models[i].ProviderID == "" && pid != "" {
			models[i].ProviderID = pid
		}
	}
	return models, nil
}

// ProbeModelInput carries parameters to actively probe a single model's multimodal/context capabilities.
type ProbeModelInput struct {
	ProviderID   string            `json:"provider_id,omitempty"`
	Protocol     string            `json:"protocol,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	APIKey       string            `json:"api_key,omitempty"`
	ProxyURL     string            `json:"proxy_url,omitempty"`
	ExtraHeaders map[string]string `json:"extra_headers,omitempty"`
	ModelID      string            `json:"model_id"`
}

// ProbeModel actively probes whether a model supports multimodal vision inputs (and context length on Ollama).
func (s *ModelService) ProbeModel(ctx context.Context, in ProbeModelInput) (*agent.ModelProbeResult, error) {
	ctx = defaultCtx(ctx)
	cfg := s.k.Config.Current()
	pid := strings.TrimSpace(in.ProviderID)

	protocol := strings.TrimSpace(in.Protocol)
	baseURL := strings.TrimSpace(in.BaseURL)
	proxyURL := strings.TrimSpace(in.ProxyURL)
	extra := map[string]string{}
	if pid != "" {
		if existing, ok := findProviderConfig(cfg, pid); ok {
			if protocol == "" {
				protocol = existing.Protocol
			}
			if baseURL == "" {
				baseURL = existing.BaseURL
			}
			if proxyURL == "" {
				proxyURL = existing.ProxyURL
			}
			for k, v := range existing.ExtraHeaders {
				extra[k] = v
			}
		}
	}
	for k, v := range in.ExtraHeaders {
		extra[k] = v
	}
	protocol = agent.NormalizeProtocol(protocol)
	if baseURL == "" && protocol == agent.ProtocolOpenAICompatible && cfg != nil {
		baseURL = cfg.Models.DefaultBaseURL
	}
	if proxyURL == "" && cfg != nil {
		proxyURL = cfg.Models.ProxyURL
	}

	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" && pid != "" && s.k.Secrets != nil {
		if saved, err := s.k.Secrets.Get(storage.ProviderAPIKeyName(pid)); err == nil {
			apiKey = saved
		}
	}

	res, err := agent.ProbeModelCapabilities(ctx, protocol, baseURL, apiKey, proxyURL, extra, in.ModelID)
	if err != nil {
		return nil, err
	}
	res.ProviderID = pid
	return res, nil
}

// ListRemoteModels queries GET /models for a configured providerID.
func (s *ModelService) ListRemoteModels(ctx context.Context, providerID string) ([]sdk.ModelMeta, error) {
	return s.FetchModels(ctx, FetchModelsInput{ProviderID: providerID})
}

// TestProvider verifies live connectivity and credentials by querying GET /models on providerID.
func (s *ModelService) TestProvider(ctx context.Context, providerID string) (*ProviderTestResult, error) {
	ctx = defaultCtx(ctx)
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return nil, errors.New("models: provider id must not be empty")
	}

	cfg := s.k.Config.Current()
	if _, ok := findProviderConfig(cfg, providerID); !ok && providerID != "default" {
		return nil, fmt.Errorf("%w: provider %s", sdk.ErrNotFound, providerID)
	}

	start := time.Now()
	provider := s.k.getOrCreateProvider(providerID)
	models, err := provider.ListModels(ctx)
	latencyMs := time.Since(start).Milliseconds()

	if err != nil {
		return &ProviderTestResult{
			ProviderID: providerID,
			OK:         false,
			LatencyMs:  latencyMs,
			Error:      err.Error(),
		}, err
	}

	return &ProviderTestResult{
		ProviderID: providerID,
		OK:         true,
		LatencyMs:  latencyMs,
		Models:     models,
	}, nil
}

// ---------------------------------------------------------------------------
// 8. DiagnosticsService
// ---------------------------------------------------------------------------

// ImportConfigResult wraps the updated EffectiveConfig and applied ImportDiff for single-return RPC bindings.
type ImportConfigResult struct {
	Config *config.EffectiveConfig `json:"config"`
	Diff   *config.ImportDiff      `json:"diff"`
}

// DiagnosticsService exposes portable config export/import, structured log viewing,
// one-click diagnostics zip generation, and local audit log queries.
type DiagnosticsService struct {
	k *Kernel
}

// NewDiagnosticsService creates a DiagnosticsService bound to k.
func NewDiagnosticsService(k *Kernel) *DiagnosticsService {
	return &DiagnosticsService{k: k}
}

func (s *DiagnosticsService) ExportConfigBundle(opts config.ExportOptions) (string, error) {
	raw, err := s.k.Config.ExportBundle(s.k.Secrets, opts)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *DiagnosticsService) PreviewImportConfig(raw string) (*config.ImportDiff, error) {
	return s.k.Config.PreviewImportDiff([]byte(raw))
}

func (s *DiagnosticsService) ImportConfigBundle(ctx context.Context, raw string, opts config.ImportOptions) (*ImportConfigResult, error) {
	eff, diff, err := s.k.Config.ImportBundle(defaultCtx(ctx), []byte(raw), s.k.Secrets, opts)
	if err != nil {
		return nil, err
	}
	return &ImportConfigResult{
		Config: eff,
		Diff:   diff,
	}, nil
}

func (s *DiagnosticsService) ReadRecentLogs(filter logging.LogFilter) ([]logging.LogEntry, error) {
	return s.k.Logging.ReadRecentLogs(filter)
}

func (s *DiagnosticsService) ExportDiagnosticsZip(destPath string) (string, error) {
	destPath = strings.TrimSpace(destPath)
	if destPath == "" {
		destPath = filepath.Join(s.k.DataDir, "logs", fmt.Sprintf("owl-diagnostics-%s.zip", time.Now().Format("20060102-150405")))
	}
	cfg := s.k.Config.Current().Clone()
	info := logging.DiagnosticsInfo{
		AppName:        cfg.AppName,
		AppVersion:     s.k.AppVersion,
		RedactedConfig: cfg,
		DBHealth:       s.k.DB.HealthCheck(context.Background()),
	}
	if err := s.k.Logging.ExportDiagnosticsZip(destPath, info); err != nil {
		return "", err
	}
	return destPath, nil
}

// ListAuditLogs returns the newest persisted audit_logs entries (up to limit, default 100).
func (s *DiagnosticsService) ListAuditLogs(limit int) ([]sdk.AuditEvent, error) {
	if limit <= 0 {
		limit = defaultAuditLogLimit
	}
	if limit > maxAuditLogLimit {
		limit = maxAuditLogLimit
	}

	rows, err := s.k.DB.Reader().QueryContext(context.Background(), `
		SELECT id, actor, source, session_id, action, decision, payload_summary, created_at
		FROM audit_logs
		ORDER BY created_at DESC, rowid DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("diagnostics: list audit logs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]sdk.AuditEvent, 0)
	for rows.Next() {
		var (
			evt     sdk.AuditEvent
			summary string
		)
		if err := rows.Scan(
			&evt.ID, &evt.Actor, &evt.Source, &evt.SessionID,
			&evt.Action, &evt.Decision, &summary, &evt.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("diagnostics: scan audit log: %w", err)
		}
		evt.PayloadSummary = json.RawMessage(summary)
		out = append(out, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("diagnostics: iterate audit logs: %w", err)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 9. PluginService
// ---------------------------------------------------------------------------

// SlotRegistrationSpec describes a built-in or plugin registration targeting a preset UI slot.
type SlotRegistrationSpec struct {
	ID        string `json:"id"`
	PluginID  string `json:"plugin_id"`
	Slot      string `json:"slot"`
	Tier      string `json:"tier"` // "native" | "declarative" | "iframe"
	Title     string `json:"title"`
	Order     int    `json:"order"`
	KeepAlive bool   `json:"keep_alive,omitempty"`
}

// SlotSpec describes one of Owl's preset UI extension slots and its Phase 1 built-in registrations.
type SlotSpec struct {
	ID                   string                 `json:"id"`
	Shape                string                 `json:"shape"` // "single" | "list" | "keyed"
	Description          string                 `json:"description"`
	AllowedTiers         []string               `json:"allowed_tiers"`
	KeepAliveSupported   bool                   `json:"keep_alive_supported"`
	BuiltinRegistrations []SlotRegistrationSpec `json:"builtin_registrations,omitempty"`
}

// BuiltinPluginInfo describes a compile-time built-in Owl module or channel plugin.
type BuiltinPluginInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"` // "channel" | "tool" | "memory" | "ui"
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Builtin     bool   `json:"builtin"`
}

// PluginService exposes Owl's Phase 1 UI slot directory and built-in plugin manifest.
type PluginService struct {
	k *Kernel
}

// NewPluginService creates a PluginService bound to k.
func NewPluginService(k *Kernel) *PluginService {
	return &PluginService{k: k}
}

// ListSlotSpecs returns Owl's 7 preset UI slots aligned with DESIGN.md Chapter 9.2.
func (s *PluginService) ListSlotSpecs() []SlotSpec {
	return []SlotSpec{
		{
			ID:                 "sidebar.apps",
			Shape:              "keyed",
			Description:        "Primary left-rail application switcher supporting Keep-Alive views and sandboxed iframe mini-apps.",
			AllowedTiers:       []string{"native", "iframe"},
			KeepAliveSupported: true,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "app:workbench", PluginID: "builtin/core-ui", Slot: "sidebar.apps", Tier: "native", Title: "Chat & Tasks", Order: 10, KeepAlive: true},
				{ID: "app:memory", PluginID: "builtin/core-ui", Slot: "sidebar.apps", Tier: "native", Title: "Memory Studio", Order: 20, KeepAlive: true},
				{ID: "app:plugins", PluginID: "builtin/core-ui", Slot: "sidebar.apps", Tier: "native", Title: "Plugins & Slots", Order: 30, KeepAlive: true},
				{ID: "app:settings", PluginID: "builtin/core-ui", Slot: "sidebar.apps", Tier: "native", Title: "Settings", Order: 40, KeepAlive: true},
			},
		},
		{
			ID:                 "conversation.header.actions",
			Shape:              "list",
			Description:        "Action buttons rendered in the top-right header of the active conversation.",
			AllowedTiers:       []string{"native", "declarative"},
			KeepAliveSupported: false,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "header:bind-workspace", PluginID: "builtin/core-ui", Slot: "conversation.header.actions", Tier: "native", Title: "Bind Workspace", Order: 10},
				{ID: "header:incognito", PluginID: "builtin/core-ui", Slot: "conversation.header.actions", Tier: "native", Title: "Incognito Toggle", Order: 20},
				{ID: "header:prompt-inspector", PluginID: "builtin/core-ui", Slot: "conversation.header.actions", Tier: "native", Title: "System Prompt Inspector", Order: 30},
				{ID: "header:export", PluginID: "builtin/core-ui", Slot: "conversation.header.actions", Tier: "native", Title: "Export JSONL / Markdown", Order: 40},
			},
		},
		{
			ID:                 "conversation.input.dock",
			Shape:              "list",
			Description:        "Toolbar extensions attached to the conversation composer dock.",
			AllowedTiers:       []string{"native", "declarative"},
			KeepAliveSupported: false,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "dock:slash-commands", PluginID: "builtin/core-ui", Slot: "conversation.input.dock", Tier: "native", Title: "Slash Commands", Order: 10},
			},
		},
		{
			ID:                 "chat.messageCard",
			Shape:              "keyed",
			Description:        "Structured interactive message cards embedded in the session timeline.",
			AllowedTiers:       []string{"native", "declarative"},
			KeepAliveSupported: false,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "card:approval-diff", PluginID: "builtin/core-ui", Slot: "chat.messageCard", Tier: "native", Title: "L2 Unified Diff Approval Card", Order: 10},
				{ID: "card:approval-shell", PluginID: "builtin/core-ui", Slot: "chat.messageCard", Tier: "native", Title: "L3 Shell Command Approval Card", Order: 20},
				{ID: "card:tool-result", PluginID: "builtin/core-ui", Slot: "chat.messageCard", Tier: "native", Title: "Collapsible Tool Result Card", Order: 30},
				{ID: "card:subagent", PluginID: "builtin/core-ui", Slot: "chat.messageCard", Tier: "native", Title: "Subagent Execution Card", Order: 40},
			},
		},
		{
			ID:                 "details.tabs",
			Shape:              "keyed",
			Description:        "Collapsible right-hand details drawer tabs with Keep-Alive support.",
			AllowedTiers:       []string{"native", "declarative", "iframe"},
			KeepAliveSupported: true,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "details:jobs", PluginID: "builtin/core-ui", Slot: "details.tabs", Tier: "native", Title: "Background Jobs & Terminal", Order: 10, KeepAlive: true},
				{ID: "details:prompt", PluginID: "builtin/core-ui", Slot: "details.tabs", Tier: "native", Title: "System Prompt Preview", Order: 20, KeepAlive: true},
				{ID: "details:subagents", PluginID: "builtin/core-ui", Slot: "details.tabs", Tier: "native", Title: "Subagent Sessions", Order: 30, KeepAlive: true},
			},
		},
		{
			ID:                 "statusbar.items",
			Shape:              "list",
			Description:        "Compact telemetry pills displayed along the bottom status bar.",
			AllowedTiers:       []string{"native", "declarative"},
			KeepAliveSupported: false,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "status:model", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "Active Model", Order: 10},
				{ID: "status:sessions", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "Running Sessions", Order: 20},
				{ID: "status:jobs", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "Background Jobs", Order: 30},
				{ID: "status:approvals", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "Pending Approvals", Order: 40},
				{ID: "status:memory-inbox", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "Pending Memory Candidates", Order: 50},
				{ID: "status:retrieval", PluginID: "builtin/core-ui", Slot: "statusbar.items", Tier: "native", Title: "BM25 Retrieval Engine", Order: 60},
			},
		},
		{
			ID:                 "settings.pages",
			Shape:              "keyed",
			Description:        "Settings center navigation pages.",
			AllowedTiers:       []string{"native", "declarative", "iframe"},
			KeepAliveSupported: false,
			BuiltinRegistrations: []SlotRegistrationSpec{
				{ID: "settings:models", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "Models & Credentials", Order: 10},
				{ID: "settings:workspaces", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "Workspaces", Order: 20},
				{ID: "settings:runtime", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "Runtime & Hot-Reload", Order: 30},
				{ID: "settings:portability", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "Import / Export & Diagnostics", Order: 40},
				{ID: "settings:audit", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "Audit Logs", Order: 50},
				{ID: "settings:about", PluginID: "builtin/core-ui", Slot: "settings.pages", Tier: "native", Title: "About", Order: 60},
			},
		},
	}
}

// ListBuiltinPlugins returns compile-time built-in modules declared in brand configuration.
func (s *PluginService) ListBuiltinPlugins() []BuiltinPluginInfo {
	cfg := s.k.Config.Current()
	catalog := map[string]BuiltinPluginInfo{
		"builtin/channel-desktop": {
			ID:          "builtin/channel-desktop",
			Name:        "Desktop Channel",
			Category:    "channel",
			Description: "Local desktop UI ChannelAdapter (channel:desktop) bridging Wails v3 / SSE and ChannelGateway.",
			Enabled:     true,
			Builtin:     true,
		},
	}

	seen := make(map[string]struct{})
	out := make([]BuiltinPluginInfo, 0, len(cfg.BuiltinPlugins)+1)
	for _, id := range cfg.BuiltinPlugins {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if info, ok := catalog[id]; ok {
			out = append(out, info)
			continue
		}
		out = append(out, BuiltinPluginInfo{
			ID:          id,
			Name:        id,
			Category:    "ui",
			Description: "Compile-time bundled brand plugin.",
			Enabled:     true,
			Builtin:     true,
		})
	}
	if _, ok := seen["builtin/channel-desktop"]; !ok {
		out = append(out, catalog["builtin/channel-desktop"])
	}
	return out
}

func (s *PluginService) ListInstalled() []plugin.PluginRecord {
	if s.k.Plugins == nil {
		return []plugin.PluginRecord{}
	}
	return s.k.Plugins.List()
}

func (s *PluginService) GetInstalled(id string) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.Get(id)
}

func (s *PluginService) ActiveSlots() []plugin.ActiveSlot {
	if s.k.Plugins == nil {
		return []plugin.ActiveSlot{}
	}
	return s.k.Plugins.ActiveSlots()
}

func (s *PluginService) ActiveThemes() []plugin.ActiveTheme {
	if s.k.Plugins == nil {
		return []plugin.ActiveTheme{}
	}
	return s.k.Plugins.ActiveThemes()
}

func (s *PluginService) ActiveFileEditors() []plugin.ActiveFileEditor {
	if s.k.Plugins == nil {
		return []plugin.ActiveFileEditor{}
	}
	return s.k.Plugins.ActiveFileEditors()
}

func (s *PluginService) InstallFromDirectory(ctx context.Context, srcDir string) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.InstallFromDirectory(defaultCtx(ctx), srcDir)
}

func (s *PluginService) InstallFromZip(ctx context.Context, zipBytes []byte) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.InstallFromZip(defaultCtx(ctx), zipBytes)
}

func (s *PluginService) Enable(ctx context.Context, id string) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.Enable(defaultCtx(ctx), id)
}

func (s *PluginService) Disable(ctx context.Context, id string) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.Disable(defaultCtx(ctx), id)
}

func (s *PluginService) Restart(ctx context.Context, id string) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.Restart(defaultCtx(ctx), id)
}

func (s *PluginService) Uninstall(ctx context.Context, id string) error {
	if s.k.Plugins == nil {
		return errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.Uninstall(defaultCtx(ctx), id)
}

func (s *PluginService) UpdateConfig(ctx context.Context, id string, cfg map[string]any) (*plugin.PluginRecord, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.UpdateConfig(defaultCtx(ctx), id, cfg)
}

func (s *PluginService) InvokeCommand(ctx context.Context, id, command string, payload map[string]any) (any, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.InvokeCommand(defaultCtx(ctx), id, command, payload)
}

func (s *PluginService) HandleAgentSDKCall(ctx context.Context, id, method string, params map[string]any) (any, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.HandleAgentSDKCall(defaultCtx(ctx), id, method, params)
}

func (s *PluginService) ListKV(ctx context.Context, id string) ([]plugin.KVEntry, error) {
	if s.k.Plugins == nil {
		return nil, errors.New("plugin manager not initialized")
	}
	return s.k.Plugins.KV().List(defaultCtx(ctx), id)
}
