package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	initHandshakeTimeout = 15 * time.Second
	sessionSetupTimeout  = 30 * time.Second
)

// ApprovalRequest describes an ACP session/request_permission call bridged to Owl's HITL engine.
type ApprovalRequest struct {
	SessionID     string
	RunID         string
	SourceChannel string
	RuntimeID     string
	ToolCallID    string
	ToolName      string
	RiskLevel     sdk.RiskLevel
	Summary       json.RawMessage
	Args          json.RawMessage
}

// ApprovalDecision carries the user's resolution back to ACPAgentRuntime.
type ApprovalDecision struct {
	Status       sdk.ApprovalStatus
	AllowSession bool
	RejectReason string
}

// ApprovalBridge connects ACPAgentRuntime permission requests to Owl's persistent approval system.
type ApprovalBridge interface {
	RequestApproval(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// Options configures an ACPAgentRuntime instance.
type Options struct {
	Config                sdk.AgentRuntimeConfig
	ClientVersion         string
	Logger                *slog.Logger
	ApprovalBridge        ApprovalBridge
	AuditSink             sdk.AuditSink
	OnCapabilitiesUpdated func(runtimeID string, caps sdk.RuntimeCapabilities)
}

type observedToolState struct {
	title    string
	kind     string
	rawInput json.RawMessage
	output   string
	exitCode *int
	finished bool
}

type activeTurnState struct {
	ctx                 context.Context
	runID               string
	sourceChannel       string
	sink                sdk.RuntimeEventSink
	policy              sdk.SessionApprovalPolicy
	unattendedDenyOnAsk bool
	readOnlySeat        bool

	mu          sync.Mutex
	tools       map[string]*observedToolState
	ctxUsedToks int
	ctxMaxToks  int
}

type acpSessionHandle struct {
	owlSessionID   string
	extSessionID   string
	currentModel   string
	modelConfigID  string
	configModelSet map[string]struct{}
	legacyModelSet map[string]struct{}
	legacyModels   []string
	client         *StdioClient
	caps           sdk.RuntimeCapabilities
	mcpCaps        mcpTransportCaps
	spec           sdk.RuntimeSessionSpec

	noticeMu         sync.Mutex
	degradedNotice   string
	noticeDispatched bool

	turnMu      sync.RWMutex
	activeTurn  *activeTurnState
	lastCtxUsed int
	lastCtxMax  int
}

// Runtime implements sdk.AgentRuntime over standard ACP (JSON-RPC 2.0 over stdio).
type Runtime struct {
	cfg                   sdk.AgentRuntimeConfig
	clientVersion         string
	logger                *slog.Logger
	approvalBridge        ApprovalBridge
	auditSink             sdk.AuditSink
	onCapabilitiesUpdated func(runtimeID string, caps sdk.RuntimeCapabilities)

	mu         sync.Mutex
	sessions   map[string]*acpSessionHandle
	cachedCaps *sdk.RuntimeCapabilities
}

var (
	_ sdk.AgentRuntime               = (*Runtime)(nil)
	_ sdk.CachedCapabilitiesProvider = (*Runtime)(nil)
	_ sdk.ForkableRuntime            = (*Runtime)(nil)

	// ErrForkNotSupported is returned when an ACP agent does not advertise sessionCapabilities.fork.
	ErrForkNotSupported = errors.New("acp: runtime does not support native session/fork")
)

// New constructs an ACPAgentRuntime for the given AgentRuntimeConfig.
func New(opts Options) *Runtime {
	ver := strings.TrimSpace(opts.ClientVersion)
	if ver == "" {
		ver = "0.5.0"
	}
	return &Runtime{
		cfg:                   opts.Config,
		clientVersion:         ver,
		logger:                opts.Logger,
		approvalBridge:        opts.ApprovalBridge,
		auditSink:             opts.AuditSink,
		onCapabilitiesUpdated: opts.OnCapabilitiesUpdated,
		sessions:              make(map[string]*acpSessionHandle),
	}
}

func (r *Runtime) ID() string   { return r.cfg.ID }
func (r *Runtime) Kind() string { return sdk.RuntimeKindACP }

// Config returns a copy of this runtime's persisted configuration.
func (r *Runtime) Config() sdk.AgentRuntimeConfig {
	return r.cfg
}

// CachedCapabilities returns the most recently negotiated capabilities without spawning a probe.
func (r *Runtime) CachedCapabilities() (sdk.RuntimeCapabilities, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cachedCaps == nil {
		return sdk.RuntimeCapabilities{}, false
	}
	return *r.cachedCaps, true
}

// Capabilities returns cached capabilities when known, or probes the ACP binary via initialize.
func (r *Runtime) Capabilities(ctx context.Context) (sdk.RuntimeCapabilities, error) {
	r.mu.Lock()
	if r.cachedCaps != nil {
		caps := *r.cachedCaps
		r.mu.Unlock()
		return caps, nil
	}
	r.mu.Unlock()

	probeRes := Probe(ctx, r.cfg, r.clientVersion, r.logger)
	if !probeRes.Available {
		return sdk.RuntimeCapabilities{}, errors.New(probeRes.Error)
	}
	r.mu.Lock()
	capsCopy := probeRes.Capabilities
	r.cachedCaps = &capsCopy
	r.mu.Unlock()
	return probeRes.Capabilities, nil
}

// EnsureSession spawns (or reuses) the ACP subprocess for spec.OwlSessionID, negotiates
// initialize capabilities and multi-root additionalDirectories, and creates/loads the ACP session.
func (r *Runtime) EnsureSession(ctx context.Context, spec sdk.RuntimeSessionSpec) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	owlSessionID := strings.TrimSpace(spec.OwlSessionID)
	if owlSessionID == "" {
		return "", errors.New("acp: owl_session_id must not be empty")
	}

	r.mu.Lock()
	existing := r.sessions[owlSessionID]
	r.mu.Unlock()

	if existing != nil && existing.client != nil && existing.client.Alive() {
		if sameWorkspaceBinding(existing.spec, spec) {
			existing.spec = spec
			return existing.extSessionID, nil
		}
		_ = r.Close(ctx, owlSessionID)
	}

	additionalPaths := make([]string, 0, len(spec.AdditionalDirs))
	for _, root := range spec.AdditionalDirs {
		if p := strings.TrimSpace(root.Path); p != "" {
			additionalPaths = append(additionalPaths, p)
		}
	}

	client, caps, mcpCaps, err := r.startAndInitialize(ctx, spec.PrimaryCWD, nil)
	if err != nil {
		return "", err
	}

	var degradedNotice string
	if len(additionalPaths) > 0 && !caps.SupportsMultiRoot {
		if flag := strings.TrimSpace(r.cfg.AddDirFlag); flag != "" {
			// Restart the fresh idle subprocess with native add_dir_flag fallback args.
			client.Stop()
			extraArgs := make([]string, 0, len(additionalPaths)*2)
			for _, p := range additionalPaths {
				extraArgs = append(extraArgs, flag, p)
			}
			client, caps, mcpCaps, err = r.startAndInitialize(ctx, spec.PrimaryCWD, extraArgs)
			if err != nil {
				return "", err
			}
		} else {
			primaryLabel := filepath.Base(strings.TrimSpace(spec.PrimaryCWD))
			if primaryLabel == "" || primaryLabel == "." || primaryLabel == string(filepath.Separator) {
				primaryLabel = spec.WorkspaceName
			}
			if primaryLabel == "" {
				primaryLabel = spec.PrimaryCWD
			}
			degradedNotice = fmt.Sprintf(
				"当前 ACP 引擎（%s）暂不支持多目录工作区（additionalDirectories），已挂载主路径「%s」，其余 %d 个目录未透传。",
				r.cfg.Name, primaryLabel, len(additionalPaths),
			)
		}
	}

	handle := &acpSessionHandle{
		owlSessionID:   owlSessionID,
		client:         client,
		caps:           caps,
		mcpCaps:        mcpCaps,
		spec:           spec,
		degradedNotice: degradedNotice,
	}

	client.SetHandlers(
		func(rpcCtx context.Context, method string, params json.RawMessage) (any, error) {
			return r.handleInboundRequest(rpcCtx, handle, method, params)
		},
		func(method string, params json.RawMessage) {
			r.handleInboundNotification(handle, method, params)
		},
	)

	extSessionID, modelInfo, mcpNotice, err := r.openOrResumeACPSession(ctx, client, caps, mcpCaps, spec, additionalPaths)
	if err != nil {
		client.Stop()
		return "", err
	}
	if mcpNotice != "" {
		if handle.degradedNotice != "" {
			handle.degradedNotice += "\n" + mcpNotice
		} else {
			handle.degradedNotice = mcpNotice
		}
	}
	handle.extSessionID = extSessionID
	handle.currentModel = modelInfo.CurrentModel
	handle.modelConfigID = modelInfo.ModelConfigID
	handle.configModelSet = modelInfo.ConfigModelSet
	handle.legacyModelSet = modelInfo.LegacyModelSet
	handle.legacyModels = modelInfo.LegacyModels
	if modelInfo.CurrentModel != "" {
		handle.caps.CurrentModel = modelInfo.CurrentModel
	}
	if len(modelInfo.AvailableModels) > 0 {
		handle.caps.AvailableModels = modelInfo.AvailableModels
	}
	if desiredModel := normalizeACPModelID(spec.ModelOverride); desiredModel != "" && desiredModel != handle.currentModel {
		r.applySessionModel(ctx, handle, desiredModel)
	}

	r.mu.Lock()
	if prev := r.sessions[owlSessionID]; prev != nil && prev.client != nil && prev.client != client {
		prev.client.Stop()
	}
	if r.cachedCaps != nil && len(handle.caps.AvailableCommands) == 0 && len(r.cachedCaps.AvailableCommands) > 0 {
		handle.caps.AvailableCommands = append([]sdk.RuntimeCommand(nil), r.cachedCaps.AvailableCommands...)
	}
	r.sessions[owlSessionID] = handle
	capsCopy := handle.caps
	r.cachedCaps = &capsCopy
	onCaps := r.onCapabilitiesUpdated
	r.mu.Unlock()

	if onCaps != nil {
		go onCaps(r.cfg.ID, capsCopy)
	}

	return extSessionID, nil
}

// ForkSession invokes native ACP `session/fork` to create an independent server-side branched
// session inheriting the source external session's transcript up to the current state.
// It prefers running `session/fork` on a dedicated fresh subprocess for targetSpec.OwlSessionID
// (so forked sessions execute concurrently without sharing handles), falling back to the live
// source subprocess for in-memory-only adapters. Any colliding or empty sessionId is rejected.
func (r *Runtime) ForkSession(
	ctx context.Context,
	sourceOwlSessionID, sourceExternalSessionID string,
	targetSpec sdk.RuntimeSessionSpec,
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sourceExternalSessionID = strings.TrimSpace(sourceExternalSessionID)
	owlSessionID := strings.TrimSpace(targetSpec.OwlSessionID)
	if sourceExternalSessionID == "" {
		return "", errors.New("acp: source external_session_id must not be empty")
	}
	if owlSessionID == "" {
		return "", errors.New("acp: target owl_session_id must not be empty")
	}

	r.mu.Lock()
	cached := r.cachedCaps
	sourceHandle := r.sessions[strings.TrimSpace(sourceOwlSessionID)]
	r.mu.Unlock()

	if cached != nil && !cached.SupportsForkSession {
		return "", ErrForkNotSupported
	}

	additionalPaths := make([]string, 0, len(targetSpec.AdditionalDirs))
	for _, root := range targetSpec.AdditionalDirs {
		if p := strings.TrimSpace(root.Path); p != "" {
			additionalPaths = append(additionalPaths, p)
		}
	}

	client, caps, mcpCaps, err := r.startAndInitialize(ctx, targetSpec.PrimaryCWD, nil)
	if err != nil {
		return "", err
	}

	var degradedNotice string
	if len(additionalPaths) > 0 && !caps.SupportsMultiRoot {
		if flag := strings.TrimSpace(r.cfg.AddDirFlag); flag != "" {
			client.Stop()
			extraArgs := make([]string, 0, len(additionalPaths)*2)
			for _, p := range additionalPaths {
				extraArgs = append(extraArgs, flag, p)
			}
			client, caps, mcpCaps, err = r.startAndInitialize(ctx, targetSpec.PrimaryCWD, extraArgs)
			if err != nil {
				return "", err
			}
		} else {
			primaryLabel := filepath.Base(strings.TrimSpace(targetSpec.PrimaryCWD))
			if primaryLabel == "" || primaryLabel == "." || primaryLabel == string(filepath.Separator) {
				primaryLabel = targetSpec.WorkspaceName
			}
			if primaryLabel == "" {
				primaryLabel = targetSpec.PrimaryCWD
			}
			degradedNotice = fmt.Sprintf(
				"当前 ACP 引擎（%s）暂不支持多目录工作区（additionalDirectories），已挂载主路径「%s」，其余 %d 个目录未透传。",
				r.cfg.Name, primaryLabel, len(additionalPaths),
			)
		}
	}

	if !caps.SupportsForkSession {
		client.Stop()
		r.mu.Lock()
		capsCopy := caps
		r.cachedCaps = &capsCopy
		r.mu.Unlock()
		return "", ErrForkNotSupported
	}

	handle := &acpSessionHandle{
		owlSessionID:   owlSessionID,
		client:         client,
		caps:           caps,
		mcpCaps:        mcpCaps,
		spec:           targetSpec,
		degradedNotice: degradedNotice,
	}
	client.SetHandlers(
		func(rpcCtx context.Context, method string, params json.RawMessage) (any, error) {
			return r.handleInboundRequest(rpcCtx, handle, method, params)
		},
		func(method string, params json.RawMessage) {
			r.handleInboundNotification(handle, method, params)
		},
	)

	forkedExtID, modelInfo, mcpNotice, forkErr := r.callACPSessionFork(ctx, client, caps, mcpCaps, sourceExternalSessionID, targetSpec, additionalPaths)
	if forkErr == nil && forkedExtID != "" && forkedExtID != sourceExternalSessionID {
		if mcpNotice != "" {
			if handle.degradedNotice != "" {
				handle.degradedNotice += "\n" + mcpNotice
			} else {
				handle.degradedNotice = mcpNotice
			}
		}
		handle.extSessionID = forkedExtID
		handle.spec.ExternalSessionID = forkedExtID
		handle.currentModel = modelInfo.CurrentModel
		handle.modelConfigID = modelInfo.ModelConfigID
		handle.configModelSet = modelInfo.ConfigModelSet
		handle.legacyModelSet = modelInfo.LegacyModelSet
		handle.legacyModels = modelInfo.LegacyModels
		if modelInfo.CurrentModel != "" {
			handle.caps.CurrentModel = modelInfo.CurrentModel
		}
		if len(modelInfo.AvailableModels) > 0 {
			handle.caps.AvailableModels = modelInfo.AvailableModels
		}
		if desiredModel := normalizeACPModelID(targetSpec.ModelOverride); desiredModel != "" && desiredModel != handle.currentModel {
			r.applySessionModel(ctx, handle, desiredModel)
		}

		r.mu.Lock()
		if prev := r.sessions[owlSessionID]; prev != nil && prev.client != nil && prev.client != client {
			prev.client.Stop()
		}
		if r.cachedCaps != nil && len(handle.caps.AvailableCommands) == 0 && len(r.cachedCaps.AvailableCommands) > 0 {
			handle.caps.AvailableCommands = append([]sdk.RuntimeCommand(nil), r.cachedCaps.AvailableCommands...)
		}
		r.sessions[owlSessionID] = handle
		capsCopy := handle.caps
		r.cachedCaps = &capsCopy
		onCaps := r.onCapabilitiesUpdated
		r.mu.Unlock()

		if onCaps != nil {
			go onCaps(r.cfg.ID, capsCopy)
		}
		return forkedExtID, nil
	}

	// Fresh subprocess fork failed or returned a colliding ID; tear down fresh process first.
	client.Stop()
	if forkErr == nil {
		forkErr = fmt.Errorf("acp %s: session/fork returned colliding or empty sessionId %q", r.cfg.ID, forkedExtID)
	}

	// Fallback for in-memory-only ACP adapters that can only fork sessions hosted inside the live source process.
	if sourceHandle != nil && sourceHandle.client != nil && sourceHandle.client.Alive() && sourceHandle.caps.SupportsForkSession {
		altExtID, _, _, altErr := r.callACPSessionFork(ctx, sourceHandle.client, sourceHandle.caps, sourceHandle.mcpCaps, sourceExternalSessionID, targetSpec, additionalPaths)
		if altErr == nil && altExtID != "" && altExtID != sourceExternalSessionID {
			return altExtID, nil
		}
	}

	return "", forkErr
}

func (r *Runtime) callACPSessionFork(
	ctx context.Context,
	client *StdioClient,
	caps sdk.RuntimeCapabilities,
	mcpCaps mcpTransportCaps,
	sourceExternalSessionID string,
	spec sdk.RuntimeSessionSpec,
	additionalPaths []string,
) (string, sessionModelDiscovery, string, error) {
	setupCtx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()

	mcpServers := []any{}
	if len(spec.MCPServers) > 0 {
		mcpServers = convertMCPServers(spec.MCPServers, mcpCaps)
	}

	var passAdditional []string
	if caps.SupportsMultiRoot && len(additionalPaths) > 0 {
		passAdditional = additionalPaths
	}

	var forkRes sessionNewResult
	var mcpFallbackNotice string
	if err := client.Call(setupCtx, MethodSessionFork, sessionForkParams{
		SessionID:             sourceExternalSessionID,
		CWD:                   spec.PrimaryCWD,
		AdditionalDirectories: passAdditional,
		MCPServers:            mcpServers,
	}, &forkRes); err != nil {
		if len(mcpServers) > 0 && ctx.Err() == nil {
			retryCtx, retryCancel := context.WithTimeout(ctx, sessionSetupTimeout)
			var retryRes sessionNewResult
			retryErr := client.Call(retryCtx, MethodSessionFork, sessionForkParams{
				SessionID:             sourceExternalSessionID,
				CWD:                   spec.PrimaryCWD,
				AdditionalDirectories: passAdditional,
				MCPServers:            []any{},
			}, &retryRes)
			retryCancel()
			if retryErr == nil && strings.TrimSpace(retryRes.SessionID) != "" {
				forkRes = retryRes
				mcpFallbackNotice = fmt.Sprintf(
					"ACP 引擎（%s）分叉会话透传 MCP 服务失败，已自动降级为不透传 MCP 启动会话（原错误：%s）。",
					r.cfg.Name, err.Error(),
				)
			} else {
				return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/fork failed: %w", r.cfg.ID, err)
			}
		} else {
			return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/fork failed: %w", r.cfg.ID, err)
		}
	}

	sessionID := strings.TrimSpace(forkRes.SessionID)
	if sessionID == "" {
		return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/fork returned empty sessionId", r.cfg.ID)
	}
	return sessionID, extractSessionModels(forkRes), mcpFallbackNotice, nil
}

func (r *Runtime) startAndInitialize(ctx context.Context, cwd string, extraArgs []string) (*StdioClient, sdk.RuntimeCapabilities, mcpTransportCaps, error) {
	args := make([]string, 0, len(r.cfg.Args)+len(extraArgs))
	args = append(args, r.cfg.Args...)
	args = append(args, extraArgs...)

	client, err := StartStdioClient(StartOptions{
		RuntimeID: r.cfg.ID,
		Command:   r.cfg.Command,
		Args:      args,
		Env:       r.cfg.Env,
		Dir:       cwd,
		Logger:    r.logger,
	})
	if err != nil {
		return nil, sdk.RuntimeCapabilities{}, mcpTransportCaps{}, err
	}

	initCtx, cancel := context.WithTimeout(ctx, initHandshakeTimeout)
	defer cancel()

	var initRes initializeResult
	if err := client.Call(initCtx, MethodInitialize, initializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientInfo: implementationInfo{
			Name:    "owl",
			Title:   "Owl",
			Version: r.clientVersion,
		},
		ClientCapabilities: clientCapabilities{
			FS: fsClientCapabilities{
				ReadTextFile:  false,
				WriteTextFile: false,
			},
			Terminal: false,
		},
	}, &initRes); err != nil {
		client.Stop()
		return nil, sdk.RuntimeCapabilities{}, mcpTransportCaps{}, fmt.Errorf("acp %s: initialize failed: %w", r.cfg.ID, err)
	}

	caps, mcpCaps := parseAgentCapabilitiesDetailed(initRes)
	return client, caps, mcpCaps, nil
}

func (r *Runtime) openOrResumeACPSession(
	ctx context.Context,
	client *StdioClient,
	caps sdk.RuntimeCapabilities,
	mcpCaps mcpTransportCaps,
	spec sdk.RuntimeSessionSpec,
	additionalPaths []string,
) (string, sessionModelDiscovery, string, error) {
	setupCtx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()

	mcpServers := []any{}
	if len(spec.MCPServers) > 0 {
		mcpServers = convertMCPServers(spec.MCPServers, mcpCaps)
	}

	var passAdditional []string
	if caps.SupportsMultiRoot && len(additionalPaths) > 0 {
		passAdditional = additionalPaths
	}

	if extID := strings.TrimSpace(spec.ExternalSessionID); extID != "" && caps.SupportsLoadSession {
		loadParams := sessionLoadParams{
			SessionID:             extID,
			CWD:                   spec.PrimaryCWD,
			AdditionalDirectories: passAdditional,
			MCPServers:            mcpServers,
		}
		var loadRes sessionNewResult
		if err := client.Call(setupCtx, MethodSessionLoad, loadParams, &loadRes); err == nil {
			resolvedID := strings.TrimSpace(loadRes.SessionID)
			if resolvedID == "" {
				resolvedID = extID
			}
			return resolvedID, extractSessionModels(loadRes), "", nil
		}
		var resumeRes sessionNewResult
		if err := client.Call(setupCtx, MethodSessionResume, loadParams, &resumeRes); err == nil {
			resolvedID := strings.TrimSpace(resumeRes.SessionID)
			if resolvedID == "" {
				resolvedID = extID
			}
			return resolvedID, extractSessionModels(resumeRes), "", nil
		}
	}

	var newRes sessionNewResult
	var mcpFallbackNotice string
	if err := client.Call(setupCtx, MethodSessionNew, sessionNewParams{
		CWD:                   spec.PrimaryCWD,
		AdditionalDirectories: passAdditional,
		MCPServers:            mcpServers,
	}, &newRes); err != nil {
		// Some ACP runtimes (e.g. DeepSeek Harness) connect eagerly to every forwarded MCP server during session/new.
		// If a flaky or unreachable MCP server fails setup, retry once without forwarded MCP servers and warn the user.
		if len(mcpServers) > 0 && ctx.Err() == nil {
			retryCtx, retryCancel := context.WithTimeout(ctx, sessionSetupTimeout)
			var retryRes sessionNewResult
			retryErr := client.Call(retryCtx, MethodSessionNew, sessionNewParams{
				CWD:                   spec.PrimaryCWD,
				AdditionalDirectories: passAdditional,
				MCPServers:            []any{},
			}, &retryRes)
			retryCancel()
			if retryErr == nil && strings.TrimSpace(retryRes.SessionID) != "" {
				newRes = retryRes
				mcpFallbackNotice = fmt.Sprintf(
					"ACP 引擎（%s）初始化透传 MCP 服务失败，已自动降级为不透传 MCP 启动会话（原错误：%s）。",
					r.cfg.Name, err.Error(),
				)
			} else {
				return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/new failed: %w", r.cfg.ID, err)
			}
		} else {
			return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/new failed: %w", r.cfg.ID, err)
		}
	}
	sessionID := strings.TrimSpace(newRes.SessionID)
	if sessionID == "" {
		return "", sessionModelDiscovery{}, "", fmt.Errorf("acp %s: session/new returned empty sessionId", r.cfg.ID)
	}
	return sessionID, extractSessionModels(newRes), mcpFallbackNotice, nil
}

func (r *Runtime) applySessionModel(ctx context.Context, handle *acpSessionHandle, modelID string) {
	if handle == nil || handle.client == nil || modelID == "" {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	tryConfigOption := func() error {
		if handle.modelConfigID == "" {
			return errors.New("no model configOption advertised")
		}
		var res sessionSetConfigOptionResult
		return handle.client.Call(callCtx, MethodSessionSetConfigOption, sessionSetConfigOptionParams{
			SessionID: handle.extSessionID,
			ConfigID:  handle.modelConfigID,
			Value:     modelID,
		}, &res)
	}
	tryLegacySetModel := func() error {
		return handle.client.Call(callCtx, MethodSessionSetModel, sessionSetModelParams{
			SessionID: handle.extSessionID,
			ModelID:   modelID,
		}, nil)
	}

	_, inConfig := handle.configModelSet[modelID]
	_, inLegacy := handle.legacyModelSet[modelID]
	preferConfig := handle.modelConfigID != "" && (len(handle.legacyModelSet) == 0 || inConfig || !inLegacy)

	var appliedErr error
	if preferConfig {
		appliedErr = tryConfigOption()
		if appliedErr != nil {
			appliedErr = tryLegacySetModel()
		}
	} else {
		appliedErr = tryLegacySetModel()
		if appliedErr != nil && handle.modelConfigID != "" {
			appliedErr = tryConfigOption()
		}
	}

	if appliedErr != nil {
		if r.logger != nil {
			r.logger.Debug("acp model switch not applied",
				slog.String("runtime_id", r.cfg.ID),
				slog.String("model_id", modelID),
				slog.String("error", appliedErr.Error()),
			)
		}
		return
	}
	handle.currentModel = modelID
	handle.caps.CurrentModel = modelID
	r.mu.Lock()
	if r.cachedCaps != nil {
		r.cachedCaps.CurrentModel = modelID
	}
	r.mu.Unlock()
}

func normalizeACPModelID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// If the UI passed "<provider>/<model>", strip Owl-internal provider prefix if it matches an acp runtime id.
	if idx := strings.IndexByte(s, '/'); idx > 0 {
		prefix := s[:idx]
		if strings.HasPrefix(prefix, "acp-") {
			return strings.TrimSpace(s[idx+1:])
		}
	}
	return s
}

// RunTurn executes a single ACP session/prompt turn and streams normalized RuntimeEvents via sink.
func (r *Runtime) RunTurn(ctx context.Context, req sdk.RuntimeTurnRequest, sink sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec := req.SessionSpec
	if spec.OwlSessionID == "" {
		spec.OwlSessionID = req.SessionID
	}
	if spec.ExternalSessionID == "" {
		spec.ExternalSessionID = req.ExternalSessionID
	}
	if req.ModelOverride != "" {
		spec.ModelOverride = req.ModelOverride
	}
	if req.ApprovalPolicy != "" {
		spec.ApprovalPolicy = req.ApprovalPolicy
	}
	spec.UnattendedDenyOnAsk = req.UnattendedDenyOnAsk
	if req.ReadOnlySeat {
		spec.ReadOnlySeat = true
	}

	extID, err := r.EnsureSession(ctx, spec)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	handle := r.sessions[spec.OwlSessionID]
	r.mu.Unlock()
	if handle == nil || handle.client == nil {
		return nil, fmt.Errorf("acp %s: session handle unavailable", r.cfg.ID)
	}

	// Apply dynamic model switch if user changed session model mid-conversation.
	if desiredModel := normalizeACPModelID(spec.ModelOverride); desiredModel != "" && desiredModel != handle.currentModel {
		r.applySessionModel(ctx, handle, desiredModel)
	}

	handle.noticeMu.Lock()
	notice := ""
	if handle.degradedNotice != "" && !handle.noticeDispatched {
		notice = handle.degradedNotice
		handle.noticeDispatched = true
	}
	handle.noticeMu.Unlock()
	if notice != "" && sink != nil {
		_ = sink.Emit(ctx, sdk.RuntimeEvent{
			Kind:      sdk.RuntimeEventNotice,
			RuntimeID: r.cfg.ID,
			Level:     "warn",
			Message:   notice,
		})
	}

	policy := req.ApprovalPolicy
	if policy == "" {
		policy = spec.ApprovalPolicy
	}
	if policy == "" {
		policy = sdk.SessionApprovalDefault
	}

	turnState := &activeTurnState{
		ctx:                 ctx,
		runID:               req.RunID,
		sourceChannel:       req.SourceChannel,
		sink:                sink,
		policy:              policy,
		unattendedDenyOnAsk: req.UnattendedDenyOnAsk,
		readOnlySeat:        spec.ReadOnlySeat || req.ReadOnlySeat,
		tools:               make(map[string]*observedToolState),
	}

	handle.turnMu.Lock()
	handle.activeTurn = turnState
	handle.turnMu.Unlock()
	defer func() {
		handle.turnMu.Lock()
		if handle.activeTurn == turnState {
			handle.activeTurn = nil
		}
		handle.turnMu.Unlock()
	}()

	// Propagate context cancellation to ACP session/cancel promptly.
	cancelDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = handle.client.Notify(MethodSessionCancel, sessionCancelParams{
				SessionID: handle.extSessionID,
			})
		case <-cancelDone:
		}
	}()

	blocks := buildPromptContentBlocks(req.Prompt, req.Images)

	var promptRes sessionPromptResult
	callErr := handle.client.Call(ctx, MethodSessionPrompt, sessionPromptParams{
		SessionID: extID,
		Prompt:    blocks,
	}, &promptRes)
	close(cancelDone)

	if callErr != nil {
		return nil, callErr
	}

	res := &sdk.RuntimeTurnResult{
		Status:            sdk.SessionStatusIdle,
		ExternalSessionID: extID,
		StopReason:        promptRes.StopReason,
	}

	turnState.mu.Lock()
	turnCtxUsed := turnState.ctxUsedToks
	turnCtxMax := turnState.ctxMaxToks
	turnState.mu.Unlock()

	handle.turnMu.RLock()
	if turnCtxUsed == 0 && handle.lastCtxUsed > 0 {
		turnCtxUsed = handle.lastCtxUsed
	}
	if turnCtxMax == 0 && handle.lastCtxMax > 0 {
		turnCtxMax = handle.lastCtxMax
	}
	handle.turnMu.RUnlock()

	res.ContextUsedTokens = turnCtxUsed
	res.ContextMaxTokens = turnCtxMax

	if promptRes.Usage != nil {
		rawIn := firstPosInt(
			promptRes.Usage.InputTokens,
			promptRes.Usage.InputTokensSnake,
			promptRes.Usage.PromptTokens,
			promptRes.Usage.PromptTokensSnake,
		)
		rawOut := firstPosInt(
			promptRes.Usage.OutputTokens,
			promptRes.Usage.OutputTokensSnake,
			promptRes.Usage.CompletionTokens,
			promptRes.Usage.CompletionTokensSnake,
		)
		rawCachedRead := firstPosInt(
			promptRes.Usage.CachedReadTokens,
			promptRes.Usage.CachedReadTokensSnake,
			promptRes.Usage.CacheReadInputTokens,
			promptRes.Usage.CachedTokens,
			promptRes.Usage.CachedTokensSnake,
		)
		rawCachedWrite := firstPosInt(
			promptRes.Usage.CachedWriteTokens,
			promptRes.Usage.CachedWriteTokensSnake,
			promptRes.Usage.CacheCreationInputToks,
		)
		rawUsed := promptRes.Usage.Used
		rawMax := firstPosInt(
			promptRes.Usage.Size,
			promptRes.Usage.ContextWindow,
			promptRes.Usage.ContextWindowSnake,
		)
		promptToks, cachedRead, outToks, ctxUsed, ctxMax := normalizeUsageFields(
			rawIn, rawOut, rawCachedRead, rawCachedWrite, rawUsed, rawMax,
		)
		res.PromptTokens = promptToks
		res.OutputTokens = outToks
		res.CachedPromptTokens = cachedRead
		if ctxUsed > 0 {
			res.ContextUsedTokens = ctxUsed
		}
		if ctxMax > 0 {
			res.ContextMaxTokens = ctxMax
		}
	}
	return res, nil
}

// Cancel sends ACP session/cancel for sessionID if an active subprocess handle exists.
func (r *Runtime) Cancel(_ context.Context, sessionID, _ string) error {
	r.mu.Lock()
	handle := r.sessions[strings.TrimSpace(sessionID)]
	r.mu.Unlock()
	if handle == nil || handle.client == nil || !handle.client.Alive() {
		return nil
	}
	return handle.client.Notify(MethodSessionCancel, sessionCancelParams{
		SessionID: handle.extSessionID,
	})
}

// Close terminates and cleans up the ACP subprocess associated with sessionID.
func (r *Runtime) Close(_ context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	r.mu.Lock()
	handle := r.sessions[sessionID]
	delete(r.sessions, sessionID)
	r.mu.Unlock()
	if handle != nil && handle.client != nil {
		handle.client.Stop()
	}
	return nil
}

// Shutdown cleanly terminates every active ACP subprocess owned by this Runtime.
func (r *Runtime) Shutdown(_ context.Context) error {
	r.mu.Lock()
	handles := make([]*acpSessionHandle, 0, len(r.sessions))
	for id, h := range r.sessions {
		handles = append(handles, h)
		delete(r.sessions, id)
	}
	r.mu.Unlock()
	for _, h := range handles {
		if h != nil && h.client != nil {
			h.client.Stop()
		}
	}
	return nil
}

func (r *Runtime) handleInboundNotification(handle *acpSessionHandle, method string, params json.RawMessage) {
	if method != MethodSessionUpdate {
		return
	}

	var p sessionUpdateParams
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	var upd sessionUpdateEnvelope
	if err := json.Unmarshal(p.Update, &upd); err != nil {
		return
	}

	// Session-level capability/metadata updates may arrive right after session/new (before any active turn).
	switch upd.SessionUpdate {
	case "available_commands_update":
		cmds := convertAvailableCommands(upd.AvailableCommands)
		r.mu.Lock()
		handle.caps.AvailableCommands = cmds
		if r.cachedCaps == nil {
			cp := handle.caps
			r.cachedCaps = &cp
		} else {
			r.cachedCaps.AvailableCommands = cmds
		}
		capsCopy := *r.cachedCaps
		onCaps := r.onCapabilitiesUpdated
		r.mu.Unlock()
		if onCaps != nil {
			go onCaps(r.cfg.ID, capsCopy)
		}
		return

	case "config_option_update":
		if len(upd.ConfigOptions) > 0 {
			discovered := extractSessionModels(sessionNewResult{ConfigOptions: upd.ConfigOptions})
			r.mu.Lock()
			if discovered.ModelConfigID != "" {
				handle.modelConfigID = discovered.ModelConfigID
				handle.configModelSet = discovered.ConfigModelSet
			}
			if discovered.CurrentModel != "" {
				// Keep richer reasoning-effort variant (e.g. "deepseek-flash[low]") when config_option_update
				// only reports its base model id ("deepseek-flash").
				if !strings.HasPrefix(handle.currentModel, discovered.CurrentModel+"[") {
					handle.currentModel = discovered.CurrentModel
					handle.caps.CurrentModel = discovered.CurrentModel
				}
			}
			if len(discovered.AvailableModels) > 0 {
				// Merge with session/new legacy models (e.g. Codex reasoning-effort variants) so config_option_update
				// never wipes out models that were advertised in result.models.
				merged := mergeUniqueStrings(handle.legacyModels, discovered.AvailableModels)
				handle.caps.AvailableModels = merged
			}
			if r.cachedCaps != nil {
				if handle.caps.CurrentModel != "" {
					r.cachedCaps.CurrentModel = handle.caps.CurrentModel
				}
				if len(handle.caps.AvailableModels) > 0 {
					r.cachedCaps.AvailableModels = append([]string(nil), handle.caps.AvailableModels...)
				}
			}
			capsCopy := handle.caps
			onCaps := r.onCapabilitiesUpdated
			r.mu.Unlock()
			if onCaps != nil {
				go onCaps(r.cfg.ID, capsCopy)
			}
		}
		return
	case "usage_update":
		rawIn := firstPosInt(upd.InputTokens, upd.InputTokensSnake)
		rawOut := firstPosInt(upd.OutputTokens, upd.OutputTokensSnake)
		rawCachedRead := firstPosInt(
			upd.CachedReadTokens,
			upd.CachedReadTokensSnake,
			upd.CacheReadInputTokens,
			upd.CachedTokens,
			upd.CachedTokensSnake,
		)
		rawCachedWrite := firstPosInt(
			upd.CachedWriteTokens,
			upd.CachedWriteTokensSnake,
			upd.CacheCreationInputToks,
		)
		rawCtxUsed := upd.Used
		rawCtxMax := firstPosInt(upd.Size, upd.ContextWindow, upd.ContextWindowSnake)
		if upd.Usage != nil {
			if v := firstPosInt(upd.Usage.InputTokens, upd.Usage.InputTokensSnake, upd.Usage.PromptTokens, upd.Usage.PromptTokensSnake); v > 0 {
				rawIn = v
			}
			if v := firstPosInt(upd.Usage.OutputTokens, upd.Usage.OutputTokensSnake, upd.Usage.CompletionTokens, upd.Usage.CompletionTokensSnake); v > 0 {
				rawOut = v
			}
			if v := firstPosInt(upd.Usage.CachedReadTokens, upd.Usage.CachedReadTokensSnake, upd.Usage.CacheReadInputTokens, upd.Usage.CachedTokens, upd.Usage.CachedTokensSnake); v > 0 {
				rawCachedRead = v
			}
			if v := firstPosInt(upd.Usage.CachedWriteTokens, upd.Usage.CachedWriteTokensSnake, upd.Usage.CacheCreationInputToks); v > 0 {
				rawCachedWrite = v
			}
			if upd.Usage.Used > 0 {
				rawCtxUsed = upd.Usage.Used
			}
			if v := firstPosInt(upd.Usage.Size, upd.Usage.ContextWindow, upd.Usage.ContextWindowSnake); v > 0 {
				rawCtxMax = v
			}
		}
		inTok, cached, outTok, ctxUsed, ctxMax := normalizeUsageFields(
			rawIn, rawOut, rawCachedRead, rawCachedWrite, rawCtxUsed, rawCtxMax,
		)
		// Always cache latest session-level context occupancy even if usage_update arrived
		// right during session/load or immediately outside activeTurn boundaries.
		if ctxUsed > 0 || ctxMax > 0 {
			handle.turnMu.Lock()
			if ctxUsed > 0 {
				handle.lastCtxUsed = ctxUsed
			}
			if ctxMax > 0 {
				handle.lastCtxMax = ctxMax
			}
			active := handle.activeTurn
			handle.turnMu.Unlock()
			if active != nil {
				active.mu.Lock()
				if ctxUsed > 0 {
					active.ctxUsedToks = ctxUsed
				}
				if ctxMax > 0 {
					active.ctxMaxToks = ctxMax
				}
				active.mu.Unlock()
			}
		}
		handle.turnMu.RLock()
		turn := handle.activeTurn
		handle.turnMu.RUnlock()
		if turn != nil && turn.sink != nil && (inTok > 0 || outTok > 0 || cached > 0 || ctxUsed > 0 || ctxMax > 0) {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:               sdk.RuntimeEventUsage,
				RuntimeID:          r.cfg.ID,
				PromptTokens:       inTok,
				CachedPromptTokens: cached,
				OutputTokens:       outTok,
				ContextUsedTokens:  ctxUsed,
				ContextMaxTokens:   ctxMax,
			})
		}
		return
	}

	handle.turnMu.RLock()
	turn := handle.activeTurn
	handle.turnMu.RUnlock()
	if turn == nil || turn.sink == nil {
		return
	}

	switch upd.SessionUpdate {
	case "agent_thought_chunk":
		if delta := extractTextFromContent(upd.Content); delta != "" {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:      sdk.RuntimeEventThinkingDelta,
				RuntimeID: r.cfg.ID,
				Delta:     delta,
			})
		}

	case "agent_message_chunk":
		if delta := extractTextFromContent(upd.Content); delta != "" {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:      sdk.RuntimeEventContentDelta,
				RuntimeID: r.cfg.ID,
				Delta:     delta,
			})
		}

	case "tool_call":
		callID := strings.TrimSpace(upd.ToolCallID)
		if callID == "" {
			callID = storage.NewID()
		}
		toolName := firstNonEmpty(strings.TrimSpace(upd.Title), strings.TrimSpace(upd.Name), strings.TrimSpace(upd.Kind), "acp_tool")

		var rawInput json.RawMessage
		if isNonEmptyJSON(upd.RawInput) {
			rawInput = append(json.RawMessage(nil), upd.RawInput...)
		}
		initialOutput := extractToolUpdateOutput(upd.Content, upd.RawOutput)
		metaDelta, metaSnapshot, metaExit := extractMetaToolOutput(upd.Meta)

		turn.mu.Lock()
		st := turn.tools[callID]
		if st == nil {
			st = &observedToolState{}
			turn.tools[callID] = st
		}
		st.title = toolName
		if strings.TrimSpace(upd.Kind) != "" {
			st.kind = strings.TrimSpace(upd.Kind)
		}
		if len(rawInput) > 0 {
			st.rawInput = rawInput
		}
		if initialOutput != "" {
			st.output = mergeToolOutput(st.output, initialOutput)
		}
		if metaDelta != "" {
			st.output += metaDelta
		} else if metaSnapshot != "" {
			st.output = mergeToolOutput(st.output, metaSnapshot)
		}
		if metaExit != nil {
			st.exitCode = metaExit
		}
		effectiveArgs := buildObservedToolArgs(st.title, st.kind, st.rawInput, upd.Locations)
		effectiveKind := st.kind
		turn.mu.Unlock()

		_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
			Kind:       sdk.RuntimeEventObservedToolCall,
			RuntimeID:  r.cfg.ID,
			ToolCallID: callID,
			ToolName:   toolName,
			ToolKind:   effectiveKind,
			ToolStatus: upd.Status,
			Arguments:  effectiveArgs,
			Observed:   true,
		})

	case "tool_call_update":
		callID := strings.TrimSpace(upd.ToolCallID)
		if callID == "" {
			return
		}
		status := strings.ToLower(strings.TrimSpace(upd.Status))
		isTerminal := status == "completed" || status == "failed" || status == "cancelled"
		chunkOut := extractToolUpdateOutput(upd.Content, upd.RawOutput)
		metaDelta, metaSnapshot, metaExit := extractMetaToolOutput(upd.Meta)

		turn.mu.Lock()
		st := turn.tools[callID]
		if st == nil {
			st = &observedToolState{}
			turn.tools[callID] = st
		}

		callChanged := false
		if nextTitle := firstNonEmpty(strings.TrimSpace(upd.Title), strings.TrimSpace(upd.Name)); nextTitle != "" && nextTitle != st.title {
			st.title = nextTitle
			callChanged = true
		}
		if nextKind := strings.TrimSpace(upd.Kind); nextKind != "" && nextKind != st.kind {
			st.kind = nextKind
		}
		if isNonEmptyJSON(upd.RawInput) && !bytes.Equal(bytes.TrimSpace(upd.RawInput), bytes.TrimSpace(st.rawInput)) {
			st.rawInput = append(json.RawMessage(nil), upd.RawInput...)
			callChanged = true
		}
		if chunkOut != "" {
			st.output = mergeToolOutput(st.output, chunkOut)
		}
		if metaDelta != "" {
			st.output += metaDelta
		} else if metaSnapshot != "" {
			st.output = mergeToolOutput(st.output, metaSnapshot)
		}
		if metaExit != nil {
			st.exitCode = metaExit
		}

		toolName := firstNonEmpty(st.title, st.kind, "acp_tool")
		effectiveKind := st.kind
		effectiveArgs := buildObservedToolArgs(toolName, effectiveKind, st.rawInput, upd.Locations)
		alreadyFinished := st.finished
		if isTerminal && !alreadyFinished {
			st.finished = true
		}
		finalOut := st.output
		finalExit := st.exitCode
		turn.mu.Unlock()

		// Re-emit observed tool call whenever streaming ACP updates fill in real title / rawInput (e.g. Claude Code Bash args).
		if callChanged {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:       sdk.RuntimeEventObservedToolCall,
				RuntimeID:  r.cfg.ID,
				ToolCallID: callID,
				ToolName:   toolName,
				ToolKind:   effectiveKind,
				ToolStatus: upd.Status,
				Arguments:  effectiveArgs,
				Observed:   true,
			})
		}

		if !isTerminal || alreadyFinished {
			return
		}

		if strings.TrimSpace(finalOut) == "" {
			if finalExit != nil && *finalExit != 0 {
				finalOut = fmt.Sprintf("exit code %d", *finalExit)
			} else {
				finalOut = status
			}
		}

		_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
			Kind:       sdk.RuntimeEventObservedToolResult,
			RuntimeID:  r.cfg.ID,
			ToolCallID: callID,
			ToolName:   toolName,
			ToolKind:   effectiveKind,
			ToolStatus: status,
			Arguments:  effectiveArgs,
			Content:    finalOut,
			IsError:    status == "failed" || status == "cancelled" || (finalExit != nil && *finalExit != 0),
			Observed:   true,
		})

	case "plan":
		if len(upd.Entries) > 0 {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:      sdk.RuntimeEventPlanUpdate,
				RuntimeID: r.cfg.ID,
				Plan:      upd.Entries,
			})
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func extractToolUpdateOutput(content json.RawMessage, rawOutput json.RawMessage) string {
	if s := extractTextFromContent(content); strings.TrimSpace(s) != "" {
		return s
	}
	return extractRawOutputText(rawOutput)
}

func mergeToolOutput(prev, next string) string {
	if next == "" {
		return prev
	}
	if prev == "" {
		return next
	}
	if next == prev {
		return prev
	}
	// Many ACP agents send replacement snapshots (cumulative) rather than strict deltas.
	if strings.HasPrefix(next, prev) {
		return next
	}
	if strings.HasSuffix(prev, next) {
		return prev
	}
	return prev + "\n" + next
}

func buildObservedToolArgs(toolName, kind string, rawInput json.RawMessage, locations []toolLocation) json.RawMessage {
	if isNonEmptyJSON(rawInput) {
		return rawInput
	}
	meta := map[string]any{}
	if toolName != "" {
		meta["title"] = toolName
	}
	if kind != "" {
		meta["kind"] = kind
	}
	if len(locations) > 0 {
		meta["locations"] = locations
	}
	if len(meta) == 0 {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func (r *Runtime) handleInboundRequest(rpcCtx context.Context, handle *acpSessionHandle, method string, params json.RawMessage) (any, error) {
	if method != MethodSessionRequestPermission {
		return nil, fmt.Errorf("acp: unsupported client method %q", method)
	}

	var req requestPermissionParams
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("acp: decode session/request_permission: %w", err)
	}

	handle.turnMu.RLock()
	turn := handle.activeTurn
	handle.turnMu.RUnlock()

	evalCtx := rpcCtx
	policy := handle.spec.ApprovalPolicy
	unattendedDenyOnAsk := handle.spec.UnattendedDenyOnAsk
	readOnlySeat := handle.spec.ReadOnlySeat
	runID := ""
	sourceChannel := "channel:desktop"
	if turn != nil {
		if turn.ctx != nil {
			evalCtx = turn.ctx
		}
		policy = turn.policy
		unattendedDenyOnAsk = turn.unattendedDenyOnAsk
		if turn.readOnlySeat {
			readOnlySeat = true
		}
		runID = turn.runID
		if turn.sourceChannel != "" {
			sourceChannel = turn.sourceChannel
		}
	}
	if policy == "" {
		policy = sdk.SessionApprovalDefault
	}

	targetPaths := collectPermissionTargetPaths(handle.spec.PrimaryCWD, req.ToolCall)
	mutating := isMutatingToolCall(req.ToolCall.Kind, req.ToolCall.Title)
	hitsReadOnly, readonlyPath := hitsReadOnlyRoot(handle.spec, targetPaths)
	readonlyViolation := hitsReadOnly && mutating
	outsideWorkspace := hitsOutsideWorkspace(handle.spec, targetPaths)

	risk := sdk.RiskL2Session
	if readonlyViolation || mutating || outsideWorkspace {
		risk = sdk.RiskL3Always
	} else if !mutating {
		risk = sdk.RiskL1Auto
	}

	toolName := strings.TrimSpace(req.ToolCall.Title)
	if toolName == "" {
		toolName = strings.TrimSpace(req.ToolCall.Kind)
	}
	if toolName == "" {
		toolName = "acp_permission"
	}
	toolCallID := strings.TrimSpace(req.ToolCall.ToolCallID)
	if toolCallID == "" {
		toolCallID = storage.NewID()
	}

	summaryMap := map[string]any{
		"runtime_id": r.cfg.ID,
		"tool_kind":  req.ToolCall.Kind,
		"title":      toolName,
	}
	if len(targetPaths) > 0 {
		summaryMap["paths"] = targetPaths
	}
	if readonlyViolation {
		summaryMap["readonly_violation"] = true
		summaryMap["readonly_path"] = readonlyPath
		summaryMap["readonly_warning"] = "目标位于项目只读路径，禁止自动放行"
	}
	if outsideWorkspace {
		summaryMap["outside_workspace"] = true
	}
	summaryRaw, _ := json.Marshal(summaryMap)

	argsRaw := req.ToolCall.RawInput
	if len(argsRaw) == 0 || !json.Valid(argsRaw) {
		argsRaw = summaryRaw
	}

	recordAudit := func(decision string) {
		if r.auditSink == nil {
			return
		}
		_ = r.auditSink.Record(context.Background(), sdk.AuditEvent{
			Actor:          "local",
			Source:         "acp:" + r.cfg.ID,
			SessionID:      handle.owlSessionID,
			Action:         "acp.permission:" + toolName,
			Decision:       decision,
			PayloadSummary: summaryRaw,
		})
	}

	// Hard read-only seat enforcement: unconditionally reject any mutating permission request
	// without popping an approval card (even under allow_all).
	if readOnlySeat && mutating {
		recordAudit("deny")
		return selectPermissionOption(req.Options, false, false), nil
	}

	autoAllow := false
	switch {
	case readonlyViolation:
		// Read-only workspace path guard: NEVER auto-allow writes/deletes into readonly roots.
		autoAllow = false
	case policy == sdk.SessionApprovalAllowAll:
		autoAllow = true
	case policy == sdk.SessionApprovalSmart:
		autoAllow = !mutating && !outsideWorkspace
	default:
		autoAllow = false
	}

	if autoAllow {
		recordAudit("allow")
		return selectPermissionOption(req.Options, true, false), nil
	}

	if unattendedDenyOnAsk || r.approvalBridge == nil {
		recordAudit("deny")
		return selectPermissionOption(req.Options, false, false), nil
	}

	decision, err := r.approvalBridge.RequestApproval(evalCtx, ApprovalRequest{
		SessionID:     handle.owlSessionID,
		RunID:         runID,
		SourceChannel: sourceChannel,
		RuntimeID:     r.cfg.ID,
		ToolCallID:    toolCallID,
		ToolName:      toolName,
		RiskLevel:     risk,
		Summary:       summaryRaw,
		Args:          argsRaw,
	})
	if err != nil {
		recordAudit("cancelled")
		return requestPermissionResult{
			Outcome: permissionOutcome{Outcome: "cancelled"},
		}, nil
	}

	switch decision.Status {
	case sdk.ApprovalApproved:
		recordAudit("allow")
		return selectPermissionOption(req.Options, true, decision.AllowSession), nil
	case sdk.ApprovalRejected:
		recordAudit("deny")
		return selectPermissionOption(req.Options, false, false), nil
	default:
		recordAudit("cancelled")
		return requestPermissionResult{
			Outcome: permissionOutcome{Outcome: "cancelled"},
		}, nil
	}
}

func selectPermissionOption(options []permissionOption, allow bool, allowAlways bool) requestPermissionResult {
	if len(options) == 0 {
		return requestPermissionResult{
			Outcome: permissionOutcome{Outcome: "cancelled"},
		}
	}

	var preferred []string
	if allow {
		if allowAlways {
			preferred = []string{"allow_always", "allow_once"}
		} else {
			preferred = []string{"allow_once", "allow_always"}
		}
	} else {
		preferred = []string{"reject_once", "reject_always"}
	}

	for _, kind := range preferred {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), kind) && strings.TrimSpace(opt.OptionID) != "" {
				return requestPermissionResult{
					Outcome: permissionOutcome{
						Outcome:  "selected",
						OptionID: opt.OptionID,
					},
				}
			}
		}
	}

	// Fallback by option name prefix when non-standard kinds are used.
	for _, opt := range options {
		name := strings.ToLower(strings.TrimSpace(opt.Name))
		if allow && (strings.Contains(name, "allow") || strings.Contains(name, "approve") || strings.Contains(name, "yes")) {
			return requestPermissionResult{
				Outcome: permissionOutcome{
					Outcome:  "selected",
					OptionID: opt.OptionID,
				},
			}
		}
		if !allow && (strings.Contains(name, "reject") || strings.Contains(name, "deny") || strings.Contains(name, "no")) {
			return requestPermissionResult{
				Outcome: permissionOutcome{
					Outcome:  "selected",
					OptionID: opt.OptionID,
				},
			}
		}
	}

	return requestPermissionResult{
		Outcome: permissionOutcome{Outcome: "cancelled"},
	}
}

func isMutatingToolCall(kind, title string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "read", "search", "think", "fetch":
		return false
	case "edit", "delete", "move", "execute", "write":
		return true
	}
	lowerTitle := strings.ToLower(strings.TrimSpace(title))
	for _, kw := range []string{"write", "edit", "delete", "remove", "rm ", "mv ", "mkdir", "patch", "exec", "shell", "bash", "run", "command", "terminal"} {
		if strings.Contains(lowerTitle, kw) {
			return true
		}
	}
	if strings.Contains(lowerTitle, "read") || strings.Contains(lowerTitle, "search") || strings.Contains(lowerTitle, "list") || strings.Contains(lowerTitle, "grep") {
		return false
	}
	// Unknown tool kinds default to mutating for fail-closed safety.
	return true
}

func collectPermissionTargetPaths(cwd string, tc permissionToolCall) []string {
	seen := make(map[string]struct{})
	var out []string
	addPath := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if !filepath.IsAbs(p) && strings.TrimSpace(cwd) != "" {
			p = filepath.Join(cwd, p)
		}
		canon, err := workspace.CanonicalizePath(p)
		if err != nil {
			canon = filepath.Clean(p)
		}
		if _, dup := seen[canon]; dup {
			return
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}

	for _, loc := range tc.Locations {
		addPath(loc.Path)
	}
	if len(tc.RawInput) > 0 && json.Valid(tc.RawInput) {
		var parsed any
		if err := json.Unmarshal(tc.RawInput, &parsed); err == nil {
			extractPathsFromValue(parsed, addPath)
		}
	}
	return out
}

func extractPathsFromValue(v any, add func(string)) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "path", "file_path", "filepath", "target_path", "targetpath", "destination", "dest", "file", "dir", "directory", "cwd", "old_path", "new_path":
				if s, ok := val.(string); ok {
					add(s)
				}
			case "paths", "files":
				if arr, ok := val.([]any); ok {
					for _, item := range arr {
						if s, ok := item.(string); ok {
							add(s)
						}
					}
				}
			default:
				extractPathsFromValue(val, add)
			}
		}
	case []any:
		for _, item := range x {
			extractPathsFromValue(item, add)
		}
	}
}

func hitsReadOnlyRoot(spec sdk.RuntimeSessionSpec, targetPaths []string) (bool, string) {
	if len(targetPaths) == 0 {
		return false, ""
	}
	var roRoots []string
	if spec.PrimaryReadOnly && strings.TrimSpace(spec.PrimaryCWD) != "" {
		if canon, err := workspace.CanonicalizePath(spec.PrimaryCWD); err == nil {
			roRoots = append(roRoots, canon)
		} else {
			roRoots = append(roRoots, filepath.Clean(spec.PrimaryCWD))
		}
	}
	for _, root := range spec.AdditionalDirs {
		if !root.ReadOnly || strings.TrimSpace(root.Path) == "" {
			continue
		}
		if canon, err := workspace.CanonicalizePath(root.Path); err == nil {
			roRoots = append(roRoots, canon)
		} else {
			roRoots = append(roRoots, filepath.Clean(root.Path))
		}
	}
	for _, p := range targetPaths {
		for _, ro := range roRoots {
			if workspace.IsWithinDir(p, ro) {
				return true, p
			}
		}
	}
	return false, ""
}

func hitsOutsideWorkspace(spec sdk.RuntimeSessionSpec, targetPaths []string) bool {
	if len(targetPaths) == 0 {
		return false
	}
	var roots []string
	if strings.TrimSpace(spec.PrimaryCWD) != "" {
		if canon, err := workspace.CanonicalizePath(spec.PrimaryCWD); err == nil {
			roots = append(roots, canon)
		} else {
			roots = append(roots, filepath.Clean(spec.PrimaryCWD))
		}
	}
	for _, root := range spec.AdditionalDirs {
		if strings.TrimSpace(root.Path) == "" {
			continue
		}
		if canon, err := workspace.CanonicalizePath(root.Path); err == nil {
			roots = append(roots, canon)
		} else {
			roots = append(roots, filepath.Clean(root.Path))
		}
	}
	if len(roots) == 0 {
		return false
	}
	for _, p := range targetPaths {
		within := false
		for _, root := range roots {
			if workspace.IsWithinDir(p, root) {
				within = true
				break
			}
		}
		if !within {
			return true
		}
	}
	return false
}

func sameWorkspaceBinding(a, b sdk.RuntimeSessionSpec) bool {
	if a.PrimaryCWD != b.PrimaryCWD || a.PrimaryReadOnly != b.PrimaryReadOnly || a.ReadOnlySeat != b.ReadOnlySeat {
		return false
	}
	if len(a.AdditionalDirs) != len(b.AdditionalDirs) {
		return false
	}
	for i := range a.AdditionalDirs {
		if a.AdditionalDirs[i] != b.AdditionalDirs[i] {
			return false
		}
	}
	return true
}

func buildPromptContentBlocks(prompt string, images []sdk.ImagePart) []contentBlock {
	cleanText := prompt
	if len(images) > 0 {
		cleanText = stripAttachedImageLines(prompt)
	}
	blocks := make([]contentBlock, 0, 1+len(images))
	if strings.TrimSpace(cleanText) != "" || len(images) == 0 {
		blocks = append(blocks, contentBlock{
			Type: "text",
			Text: cleanText,
		})
	}
	for _, img := range images {
		if strings.TrimSpace(img.Base64) == "" || strings.TrimSpace(img.MIMEType) == "" {
			continue
		}
		blocks = append(blocks, contentBlock{
			Type:     "image",
			Data:     img.Base64,
			MIMEType: img.MIMEType,
		})
	}
	return blocks
}

func stripAttachedImageLines(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	inHeader := true
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inHeader {
			if trimmed == "" {
				continue
			}
			if strings.HasPrefix(trimmed, "[Attached Image:") && strings.HasSuffix(trimmed, "]") {
				continue
			}
			if strings.HasPrefix(trimmed, "[Attached File:") && strings.HasSuffix(trimmed, "]") {
				p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached File:"), "]"))
				ext := strings.ToLower(filepath.Ext(p))
				if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif" {
					continue
				}
			}
			inHeader = false
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

type sessionModelDiscovery struct {
	CurrentModel    string
	AvailableModels []string
	LegacyModels    []string
	ModelConfigID   string
	ConfigModelSet  map[string]struct{}
	LegacyModelSet  map[string]struct{}
}

func extractSessionModels(res sessionNewResult) sessionModelDiscovery {
	out := sessionModelDiscovery{
		ConfigModelSet: make(map[string]struct{}),
		LegacyModelSet: make(map[string]struct{}),
	}
	seen := make(map[string]struct{})
	addModel := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out.AvailableModels = append(out.AvailableModels, id)
	}

	// 1. Legacy session/new result.models (still returned by Codex ACP with reasoning-effort variants).
	if res.Models != nil {
		if cur := strings.TrimSpace(res.Models.CurrentModelID); cur != "" {
			out.CurrentModel = cur
		}
		for _, id := range extractModelIDs(res.Models) {
			out.LegacyModelSet[id] = struct{}{}
			out.LegacyModels = append(out.LegacyModels, id)
			addModel(id)
		}
	}

	// 2. Stable ACP session/new result.configOptions (flat options and grouped SessionConfigSelectGroup).
	var collectChoices func(choices []sessionConfigSelectOption)
	collectChoices = func(choices []sessionConfigSelectOption) {
		for _, choice := range choices {
			if val := strings.TrimSpace(choice.Value); val != "" {
				out.ConfigModelSet[val] = struct{}{}
				addModel(val)
			}
			if len(choice.Options) > 0 {
				collectChoices(choice.Options)
			}
		}
	}

	for _, opt := range res.ConfigOptions {
		isModelOpt := strings.EqualFold(strings.TrimSpace(opt.Category), "model") ||
			strings.EqualFold(strings.TrimSpace(opt.ID), "model")
		if !isModelOpt {
			continue
		}
		if out.ModelConfigID == "" {
			out.ModelConfigID = strings.TrimSpace(opt.ID)
		}
		if out.CurrentModel == "" {
			out.CurrentModel = strings.TrimSpace(opt.CurrentValue)
		}
		collectChoices(opt.Options)
	}
	return out
}

func mergeUniqueStrings(lists ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range lists {
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

func extractModelIDs(m *sessionModelsState) []string {
	if m == nil || len(m.AvailableModels) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.AvailableModels))
	for _, item := range m.AvailableModels {
		id := strings.TrimSpace(item.ModelID)
		if id == "" {
			id = strings.TrimSpace(item.ID)
		}
		if id == "" {
			id = strings.TrimSpace(item.Name)
		}
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}
