package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/owl-agent/owl/pkg/sdk"
)

// ResolverFunc dynamically constructs or resolves an AgentRuntime by ID when not yet cached.
type ResolverFunc func(ctx context.Context, runtimeID string) (sdk.AgentRuntime, error)

// Registry manages active sdk.AgentRuntime instances by ID.
type Registry struct {
	mu       sync.RWMutex
	runtimes map[string]sdk.AgentRuntime
	resolver ResolverFunc
}

// NewRegistry creates an empty AgentRuntime Registry.
func NewRegistry() *Registry {
	return &Registry{
		runtimes: make(map[string]sdk.AgentRuntime),
	}
}

// SetResolver installs a lazy resolver used when a requested runtimeID is not yet registered.
func (r *Registry) SetResolver(fn ResolverFunc) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.resolver = fn
	r.mu.Unlock()
}

// Register stores rt under rt.ID(), replacing any prior runtime with the same ID.
func (r *Registry) Register(rt sdk.AgentRuntime) {
	if r == nil || rt == nil {
		return
	}
	id := strings.TrimSpace(rt.ID())
	if id == "" {
		return
	}
	r.mu.Lock()
	r.runtimes[id] = rt
	r.mu.Unlock()
}

// Unregister removes and returns any runtime registered under id.
func (r *Registry) Unregister(id string) sdk.AgentRuntime {
	if r == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	r.mu.Lock()
	rt := r.runtimes[id]
	delete(r.runtimes, id)
	r.mu.Unlock()
	return rt
}

// Get returns the AgentRuntime for id, falling back to the dynamic resolver if configured.
func (r *Registry) Get(ctx context.Context, id string) (sdk.AgentRuntime, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: runtime registry is nil", sdk.ErrNotFound)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		id = sdk.DefaultRuntimeID
	}

	r.mu.RLock()
	rt, ok := r.runtimes[id]
	resolver := r.resolver
	r.mu.RUnlock()
	if ok && rt != nil {
		return rt, nil
	}

	if resolver == nil {
		return nil, fmt.Errorf("%w: runtime %s", sdk.ErrNotFound, id)
	}
	resolved, err := resolver(ctx, id)
	if err != nil {
		return nil, err
	}
	if resolved == nil {
		return nil, fmt.Errorf("%w: runtime %s", sdk.ErrNotFound, id)
	}
	r.Register(resolved)
	return resolved, nil
}

// Snapshot returns all currently registered runtimes.
func (r *Registry) Snapshot() []sdk.AgentRuntime {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]sdk.AgentRuntime, 0, len(r.runtimes))
	for _, rt := range r.runtimes {
		out = append(out, rt)
	}
	r.mu.RUnlock()
	return out
}

// CloseSession invokes Close(ctx, sessionID) across all currently registered runtimes.
func (r *Registry) CloseSession(ctx context.Context, sessionID string) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	for _, rt := range r.Snapshot() {
		_ = rt.Close(ctx, sessionID)
	}
}

// CloseAll closes every runtime that implements Shutdown(context.Context) error.
func (r *Registry) CloseAll(ctx context.Context) {
	if r == nil {
		return
	}
	type shutdowner interface {
		Shutdown(context.Context) error
	}
	for _, rt := range r.Snapshot() {
		if s, ok := rt.(shutdowner); ok {
			_ = s.Shutdown(ctx)
		}
	}
}
