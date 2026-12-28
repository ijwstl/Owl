package kernel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/owl-agent/owl/core/runtime/acp"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

// AgentRuntimeView combines persisted AgentRuntimeConfig with local command availability
// and optional cached probe capabilities for the desktop UI.
type AgentRuntimeView struct {
	sdk.AgentRuntimeConfig
	CommandAvailable bool                     `json:"command_available"`
	ResolvedPath     string                   `json:"resolved_path,omitempty"`
	Capabilities     *sdk.RuntimeCapabilities `json:"capabilities,omitempty"`
}

// RuntimeService exposes CRUD and connectivity probing for pluggable AgentRuntimes.
type RuntimeService struct {
	k *Kernel

	probeMu sync.RWMutex
	probed  map[string]sdk.RuntimeCapabilities
}

// NewRuntimeService creates a RuntimeService bound to k.
func NewRuntimeService(k *Kernel) *RuntimeService {
	return &RuntimeService{
		k:      k,
		probed: make(map[string]sdk.RuntimeCapabilities),
	}
}

func (s *RuntimeService) buildView(cfg sdk.AgentRuntimeConfig) AgentRuntimeView {
	view := AgentRuntimeView{
		AgentRuntimeConfig: cfg,
	}
	if cfg.Kind == sdk.RuntimeKindNative {
		view.CommandAvailable = true
		caps := sdk.RuntimeCapabilities{
			SupportsMultiRoot:      true,
			SupportsLoadSession:    true,
			SupportsForkSession:    true,
			SupportsMCPServers:     true,
			SupportsApprovalBridge: true,
			AgentName:              "Owl Native",
		}
		view.Capabilities = &caps
		return view
	}

	ok, resolved := acp.CheckCommandAvailability(cfg.Command)
	view.CommandAvailable = ok
	view.ResolvedPath = resolved

	s.probeMu.RLock()
	if caps, found := s.probed[cfg.ID]; found {
		capsCopy := caps
		view.Capabilities = &capsCopy
	}
	s.probeMu.RUnlock()

	// Merge live cached capabilities from an active runtime (e.g. models and slash commands discovered on session/new).
	if s.k.Runtimes != nil {
		for _, rt := range s.k.Runtimes.Snapshot() {
			if rt.ID() != cfg.ID {
				continue
			}
			if provider, ok := rt.(sdk.CachedCapabilitiesProvider); ok {
				if liveCaps, ok := provider.CachedCapabilities(); ok {
					capsCopy := liveCaps
					view.Capabilities = &capsCopy
				}
			}
			break
		}
	}
	return view
}

// List returns all built-in and custom runtimes with fast PATH availability status.
func (s *RuntimeService) List(ctx context.Context) ([]AgentRuntimeView, error) {
	if s.k.DB == nil {
		return nil, errors.New("runtime service: database not initialized")
	}
	list, err := s.k.DB.ListRuntimes(defaultCtx(ctx))
	if err != nil {
		return nil, err
	}
	out := make([]AgentRuntimeView, 0, len(list))
	for _, cfg := range list {
		out = append(out, s.buildView(cfg))
	}
	return out, nil
}

// Get returns a single runtime view by ID.
func (s *RuntimeService) Get(ctx context.Context, id string) (*AgentRuntimeView, error) {
	if s.k.DB == nil {
		return nil, errors.New("runtime service: database not initialized")
	}
	cfg, err := s.k.DB.GetRuntime(defaultCtx(ctx), id)
	if err != nil {
		return nil, err
	}
	v := s.buildView(*cfg)
	return &v, nil
}

// Create registers a new custom ACP runtime.
func (s *RuntimeService) Create(ctx context.Context, cfg sdk.AgentRuntimeConfig) (*AgentRuntimeView, error) {
	if s.k.DB == nil {
		return nil, errors.New("runtime service: database not initialized")
	}
	ctx = defaultCtx(ctx)
	if strings.TrimSpace(cfg.Kind) == "" {
		cfg.Kind = sdk.RuntimeKindACP
	}
	if cfg.Kind == sdk.RuntimeKindNative {
		return nil, errors.New("cannot create duplicate native runtime")
	}
	if strings.TrimSpace(cfg.Preset) == "" {
		cfg.Preset = "custom"
	}
	saved, err := s.k.DB.UpsertRuntime(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s.invalidateRuntime(ctx, saved.ID)
	view := s.buildView(*saved)
	s.publishUpdated(view)
	return &view, nil
}

// Update modifies an existing built-in or custom runtime definition and recycles any live subprocesses.
func (s *RuntimeService) Update(ctx context.Context, id string, cfg sdk.AgentRuntimeConfig) (*AgentRuntimeView, error) {
	if s.k.DB == nil {
		return nil, errors.New("runtime service: database not initialized")
	}
	ctx = defaultCtx(ctx)
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty runtime id", sdk.ErrNotFound)
	}
	existing, err := s.k.DB.GetRuntime(ctx, id)
	if err != nil {
		return nil, err
	}

	cfg.ID = existing.ID
	cfg.Kind = existing.Kind
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = existing.Name
	}
	if strings.TrimSpace(cfg.Preset) == "" {
		cfg.Preset = existing.Preset
	}
	if existing.Kind == sdk.RuntimeKindNative {
		cfg.Enabled = true
	}
	cfg.CreatedAt = existing.CreatedAt

	saved, err := s.k.DB.UpsertRuntime(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s.invalidateRuntime(ctx, saved.ID)
	view := s.buildView(*saved)
	s.publishUpdated(view)
	return &view, nil
}

// Delete removes a custom ACP runtime and terminates any live subprocesses for it.
func (s *RuntimeService) Delete(ctx context.Context, id string) error {
	if s.k.DB == nil {
		return errors.New("runtime service: database not initialized")
	}
	ctx = defaultCtx(ctx)
	id = strings.TrimSpace(id)
	if err := s.k.DB.DeleteRuntime(ctx, id); err != nil {
		return err
	}
	s.invalidateRuntime(ctx, id)
	if s.k.Bus != nil {
		s.k.Bus.Publish(session.BusEvent{
			Type: session.BusEventRuntimeUpdated,
			Payload: map[string]any{
				"id":      id,
				"deleted": true,
			},
		})
	}
	return nil
}

// Probe tests binary availability and executes an ACP initialize handshake (5s timeout).
func (s *RuntimeService) Probe(ctx context.Context, id string) (sdk.RuntimeProbeResult, error) {
	if s.k.DB == nil {
		return sdk.RuntimeProbeResult{}, errors.New("runtime service: database not initialized")
	}
	ctx = defaultCtx(ctx)
	cfg, err := s.k.DB.GetRuntime(ctx, id)
	if err != nil {
		return sdk.RuntimeProbeResult{}, err
	}
	var logger *slog.Logger
	if s.k.Logging != nil {
		logger = s.k.Logging.ForContext(ctx, "acp")
	}
	res := acp.Probe(ctx, *cfg, s.k.AppVersion, logger)
	if res.Available {
		s.probeMu.Lock()
		s.probed[cfg.ID] = res.Capabilities
		s.probeMu.Unlock()
		s.publishUpdated(s.buildView(*cfg))
	}
	return res, nil
}

func (s *RuntimeService) invalidateRuntime(ctx context.Context, id string) {
	s.probeMu.Lock()
	delete(s.probed, id)
	s.probeMu.Unlock()

	if s.k.Runtimes == nil || id == sdk.DefaultRuntimeID {
		return
	}
	if old := s.k.Runtimes.Unregister(id); old != nil {
		type shutdowner interface {
			Shutdown(context.Context) error
		}
		if sh, ok := old.(shutdowner); ok {
			_ = sh.Shutdown(ctx)
		}
	}
}

func (s *RuntimeService) publishUpdated(view AgentRuntimeView) {
	if s.k.Bus == nil {
		return
	}
	s.k.Bus.Publish(session.BusEvent{
		Type:    session.BusEventRuntimeUpdated,
		Payload: view,
	})
}

// kernelACPApprovalBridge routes ACP session/request_permission calls to Scheduler.RequestLiveApproval.
type kernelACPApprovalBridge struct {
	k *Kernel
}

func (b *kernelACPApprovalBridge) RequestApproval(ctx context.Context, req acp.ApprovalRequest) (acp.ApprovalDecision, error) {
	if b.k == nil || b.k.Scheduler == nil {
		return acp.ApprovalDecision{Status: sdk.ApprovalCancelled}, errors.New("scheduler unavailable")
	}
	rec, err := b.k.Scheduler.RequestLiveApproval(ctx, session.LiveApprovalInput{
		SessionID:     req.SessionID,
		RunID:         req.RunID,
		SourceChannel: req.SourceChannel,
		SourceID:      req.RuntimeID,
		ToolCallID:    req.ToolCallID,
		ToolName:      req.ToolName,
		RiskLevel:     req.RiskLevel,
		Summary:       req.Summary,
		Args:          req.Args,
	})
	if err != nil {
		return acp.ApprovalDecision{Status: sdk.ApprovalCancelled}, err
	}
	if rec == nil {
		return acp.ApprovalDecision{Status: sdk.ApprovalCancelled}, nil
	}
	return acp.ApprovalDecision{
		Status:       rec.Status,
		AllowSession: rec.AllowSession,
		RejectReason: rec.RejectReason,
	}, nil
}
