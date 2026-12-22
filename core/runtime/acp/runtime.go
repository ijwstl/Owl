package acp

import (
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
	sessionSetupTimeout  = 15 * time.Second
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
	Config         sdk.AgentRuntimeConfig
	ClientVersion  string
	Logger         *slog.Logger
	ApprovalBridge ApprovalBridge
	AuditSink      sdk.AuditSink
}

type activeTurnState struct {
	ctx                 context.Context
	runID               string
	sourceChannel       string
	sink                sdk.RuntimeEventSink
	policy              sdk.SessionApprovalPolicy
	unattendedDenyOnAsk bool

	mu            sync.Mutex
	toolNames     map[string]string
	finishedTools map[string]struct{}
}

type acpSessionHandle struct {
	owlSessionID string
	extSessionID string
	currentModel string
	client       *StdioClient
	caps         sdk.RuntimeCapabilities
	spec         sdk.RuntimeSessionSpec

	noticeMu         sync.Mutex
	degradedNotice   string
	noticeDispatched bool

	turnMu     sync.RWMutex
	activeTurn *activeTurnState
}

// Runtime implements sdk.AgentRuntime over standard ACP (JSON-RPC 2.0 over stdio).
type Runtime struct {
	cfg            sdk.AgentRuntimeConfig
	clientVersion  string
	logger         *slog.Logger
	approvalBridge ApprovalBridge
	auditSink      sdk.AuditSink

	mu         sync.Mutex
	sessions   map[string]*acpSessionHandle
	cachedCaps *sdk.RuntimeCapabilities
}

var _ sdk.AgentRuntime = (*Runtime)(nil)

// New constructs an ACPAgentRuntime for the given AgentRuntimeConfig.
func New(opts Options) *Runtime {
	ver := strings.TrimSpace(opts.ClientVersion)
	if ver == "" {
		ver = "0.5.0"
	}
	return &Runtime{
		cfg:            opts.Config,
		clientVersion:  ver,
		logger:         opts.Logger,
		approvalBridge: opts.ApprovalBridge,
		auditSink:      opts.AuditSink,
		sessions:       make(map[string]*acpSessionHandle),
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

	client, caps, err := r.startAndInitialize(ctx, spec.PrimaryCWD, nil)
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
			client, caps, err = r.startAndInitialize(ctx, spec.PrimaryCWD, extraArgs)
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

	extSessionID, currentModel, models, err := r.openOrResumeACPSession(ctx, client, caps, spec, additionalPaths)
	if err != nil {
		client.Stop()
		return "", err
	}
	handle.extSessionID = extSessionID
	handle.currentModel = currentModel
	if currentModel != "" {
		handle.caps.CurrentModel = currentModel
	}
	if len(models) > 0 {
		handle.caps.AvailableModels = models
	}
	if desiredModel := normalizeACPModelID(spec.ModelOverride); desiredModel != "" && desiredModel != handle.currentModel {
		r.applySessionModel(ctx, handle, desiredModel)
	}

	r.mu.Lock()
	if prev := r.sessions[owlSessionID]; prev != nil && prev.client != nil && prev.client != client {
		prev.client.Stop()
	}
	r.sessions[owlSessionID] = handle
	capsCopy := handle.caps
	r.cachedCaps = &capsCopy
	r.mu.Unlock()

	return extSessionID, nil
}

func (r *Runtime) startAndInitialize(ctx context.Context, cwd string, extraArgs []string) (*StdioClient, sdk.RuntimeCapabilities, error) {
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
		return nil, sdk.RuntimeCapabilities{}, err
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
		return nil, sdk.RuntimeCapabilities{}, fmt.Errorf("acp %s: initialize failed: %w", r.cfg.ID, err)
	}

	caps := parseAgentCapabilities(initRes)
	return client, caps, nil
}

func (r *Runtime) openOrResumeACPSession(
	ctx context.Context,
	client *StdioClient,
	caps sdk.RuntimeCapabilities,
	spec sdk.RuntimeSessionSpec,
	additionalPaths []string,
) (string, string, []string, error) {
	setupCtx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()

	mcpServers := []acpMCPServer{}
	if caps.SupportsMCPServers && len(spec.MCPServers) > 0 {
		mcpServers = convertMCPServers(spec.MCPServers)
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
			curModel := ""
			if loadRes.Models != nil {
				curModel = strings.TrimSpace(loadRes.Models.CurrentModelID)
			}
			return resolvedID, curModel, extractModelIDs(loadRes.Models), nil
		}
		var resumeRes sessionNewResult
		if err := client.Call(setupCtx, MethodSessionResume, loadParams, &resumeRes); err == nil {
			resolvedID := strings.TrimSpace(resumeRes.SessionID)
			if resolvedID == "" {
				resolvedID = extID
			}
			curModel := ""
			if resumeRes.Models != nil {
				curModel = strings.TrimSpace(resumeRes.Models.CurrentModelID)
			}
			return resolvedID, curModel, extractModelIDs(resumeRes.Models), nil
		}
	}

	var newRes sessionNewResult
	if err := client.Call(setupCtx, MethodSessionNew, sessionNewParams{
		CWD:                   spec.PrimaryCWD,
		AdditionalDirectories: passAdditional,
		MCPServers:            mcpServers,
	}, &newRes); err != nil {
		return "", "", nil, fmt.Errorf("acp %s: session/new failed: %w", r.cfg.ID, err)
	}
	sessionID := strings.TrimSpace(newRes.SessionID)
	if sessionID == "" {
		return "", "", nil, fmt.Errorf("acp %s: session/new returned empty sessionId", r.cfg.ID)
	}
	curModel := ""
	if newRes.Models != nil {
		curModel = strings.TrimSpace(newRes.Models.CurrentModelID)
	}
	return sessionID, curModel, extractModelIDs(newRes.Models), nil
}

func (r *Runtime) applySessionModel(ctx context.Context, handle *acpSessionHandle, modelID string) {
	if handle == nil || handle.client == nil || modelID == "" {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := handle.client.Call(callCtx, MethodSessionSetModel, sessionSetModelParams{
		SessionID: handle.extSessionID,
		ModelID:   modelID,
	}, nil); err != nil {
		if r.logger != nil {
			r.logger.Debug("acp session/set_model not applied",
				slog.String("runtime_id", r.cfg.ID),
				slog.String("model_id", modelID),
				slog.String("error", err.Error()),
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
		toolNames:           make(map[string]string),
		finishedTools:       make(map[string]struct{}),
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
	if promptRes.Usage != nil {
		res.PromptTokens = promptRes.Usage.InputTokens
		if res.PromptTokens == 0 {
			res.PromptTokens = promptRes.Usage.PromptTokens
		}
		res.OutputTokens = promptRes.Usage.OutputTokens
		if res.OutputTokens == 0 {
			res.OutputTokens = promptRes.Usage.CompletionTokens
		}
		res.CachedPromptTokens = promptRes.Usage.CachedReadTokens
		if res.CachedPromptTokens == 0 {
			res.CachedPromptTokens = promptRes.Usage.CachedTokens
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
	handle.turnMu.RLock()
	turn := handle.activeTurn
	handle.turnMu.RUnlock()
	if turn == nil || turn.sink == nil {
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
		toolName := strings.TrimSpace(upd.Title)
		if toolName == "" {
			toolName = strings.TrimSpace(upd.Kind)
		}
		if toolName == "" {
			toolName = "acp_tool"
		}
		turn.mu.Lock()
		turn.toolNames[callID] = toolName
		turn.mu.Unlock()

		args := upd.RawInput
		if len(args) == 0 || !json.Valid(args) {
			meta := map[string]any{
				"title": toolName,
			}
			if upd.Kind != "" {
				meta["kind"] = upd.Kind
			}
			if len(upd.Locations) > 0 {
				meta["locations"] = upd.Locations
			}
			if b, err := json.Marshal(meta); err == nil {
				args = b
			}
		}

		_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
			Kind:       sdk.RuntimeEventObservedToolCall,
			RuntimeID:  r.cfg.ID,
			ToolCallID: callID,
			ToolName:   toolName,
			ToolKind:   upd.Kind,
			ToolStatus: upd.Status,
			Arguments:  args,
			Observed:   true,
		})

	case "tool_call_update":
		callID := strings.TrimSpace(upd.ToolCallID)
		if callID == "" {
			return
		}
		status := strings.ToLower(strings.TrimSpace(upd.Status))
		if status != "completed" && status != "failed" && status != "cancelled" {
			return
		}

		turn.mu.Lock()
		if _, already := turn.finishedTools[callID]; already {
			turn.mu.Unlock()
			return
		}
		turn.finishedTools[callID] = struct{}{}
		toolName := turn.toolNames[callID]
		turn.mu.Unlock()

		if toolName == "" {
			toolName = strings.TrimSpace(upd.Title)
		}
		if toolName == "" {
			toolName = strings.TrimSpace(upd.Kind)
		}
		if toolName == "" {
			toolName = "acp_tool"
		}

		resultContent := extractTextFromContent(upd.Content)
		if resultContent == "" && len(upd.RawOutput) > 0 && string(upd.RawOutput) != "null" {
			var plain string
			if err := json.Unmarshal(upd.RawOutput, &plain); err == nil {
				resultContent = plain
			} else {
				resultContent = string(upd.RawOutput)
			}
		}
		if resultContent == "" {
			resultContent = status
		}

		_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
			Kind:       sdk.RuntimeEventObservedToolResult,
			RuntimeID:  r.cfg.ID,
			ToolCallID: callID,
			ToolName:   toolName,
			ToolKind:   upd.Kind,
			ToolStatus: status,
			Content:    resultContent,
			IsError:    status == "failed" || status == "cancelled",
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

	case "usage_update":
		inTok := upd.InputTokens
		outTok := upd.OutputTokens
		cached := 0
		if upd.Usage != nil {
			if upd.Usage.InputTokens > 0 {
				inTok = upd.Usage.InputTokens
			}
			if upd.Usage.OutputTokens > 0 {
				outTok = upd.Usage.OutputTokens
			}
			if upd.Usage.CachedReadTokens > 0 {
				cached = upd.Usage.CachedReadTokens
			}
		}
		if inTok > 0 || outTok > 0 || cached > 0 {
			_ = turn.sink.Emit(turn.ctx, sdk.RuntimeEvent{
				Kind:               sdk.RuntimeEventUsage,
				RuntimeID:          r.cfg.ID,
				PromptTokens:       inTok,
				CachedPromptTokens: cached,
				OutputTokens:       outTok,
			})
		}
	}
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
	runID := ""
	sourceChannel := "channel:desktop"
	if turn != nil {
		if turn.ctx != nil {
			evalCtx = turn.ctx
		}
		policy = turn.policy
		unattendedDenyOnAsk = turn.unattendedDenyOnAsk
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
	if a.PrimaryCWD != b.PrimaryCWD || a.PrimaryReadOnly != b.PrimaryReadOnly {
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
