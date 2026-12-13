package hook

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/owl-agent/owl/pkg/sdk"
)

type hookEntry struct {
	id   uint64
	hook sdk.LifecycleHook
}

// Pipeline manages an ordered, thread-safe chain of sdk.LifecycleHook instances.
// Hooks execute in ascending Priority() order (tie-breaking by Name() and registration order).
type Pipeline struct {
	mu      sync.RWMutex
	entries []hookEntry
	nextID  uint64
}

// NewPipeline creates a LifecycleHook pipeline and optionally registers initial hooks.
func NewPipeline(hooks ...sdk.LifecycleHook) *Pipeline {
	p := &Pipeline{}
	for _, h := range hooks {
		p.Register(h)
	}
	return p
}

// Register adds a LifecycleHook to the pipeline and returns a reversible, idempotent
// sdk.DisposeFunc that cleanly unregisters the hook (aligning with sdk.PluginScope).
func (p *Pipeline) Register(h sdk.LifecycleHook) sdk.DisposeFunc {
	if h == nil {
		return func() error { return nil }
	}

	p.mu.Lock()
	p.nextID++
	entryID := p.nextID
	p.entries = append(p.entries, hookEntry{
		id:   entryID,
		hook: h,
	})
	p.sortLocked()
	p.mu.Unlock()

	var once sync.Once
	return func() error {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			for i, e := range p.entries {
				if e.id == entryID {
					p.entries = append(p.entries[:i], p.entries[i+1:]...)
					break
				}
			}
		})
		return nil
	}
}

// Hooks returns a point-in-time snapshot of registered hooks in execution order.
func (p *Pipeline) Hooks() []sdk.LifecycleHook {
	p.mu.RLock()
	defer p.mu.RUnlock()

	out := make([]sdk.LifecycleHook, len(p.entries))
	for i, e := range p.entries {
		out[i] = e.hook
	}
	return out
}

// BeforeLLMCall invokes OnBeforeLLMCall on all registered hooks in priority order.
// If any hook returns an error, execution halts immediately and the error is returned
// while preserving wrapped sentinels such as sdk.ErrBlockedByHook.
func (p *Pipeline) BeforeLLMCall(ctx context.Context, req *sdk.ChatRequest) error {
	for _, h := range p.Hooks() {
		if err := h.OnBeforeLLMCall(ctx, req); err != nil {
			return fmt.Errorf("hook %q (before_llm_call): %w", h.Name(), err)
		}
	}
	return nil
}

// AfterLLMCall invokes OnAfterLLMCall on all registered hooks in priority order.
// If any hook returns an error, execution halts immediately and the error is returned.
func (p *Pipeline) AfterLLMCall(ctx context.Context, resp *sdk.ChatResponse) error {
	for _, h := range p.Hooks() {
		if err := h.OnAfterLLMCall(ctx, resp); err != nil {
			return fmt.Errorf("hook %q (after_llm_call): %w", h.Name(), err)
		}
	}
	return nil
}

// BeforeToolCall invokes OnBeforeToolCall on all registered hooks in priority order.
// If any hook returns an error, execution halts immediately and the error is returned.
func (p *Pipeline) BeforeToolCall(ctx context.Context, call *sdk.ToolCall) error {
	for _, h := range p.Hooks() {
		if err := h.OnBeforeToolCall(ctx, call); err != nil {
			return fmt.Errorf("hook %q (before_tool_call): %w", h.Name(), err)
		}
	}
	return nil
}

// AfterToolCall invokes OnAfterToolCall on all registered hooks in priority order.
// If any hook returns an error, execution halts immediately and the error is returned.
func (p *Pipeline) AfterToolCall(ctx context.Context, result *sdk.ToolResult) error {
	for _, h := range p.Hooks() {
		if err := h.OnAfterToolCall(ctx, result); err != nil {
			return fmt.Errorf("hook %q (after_tool_call): %w", h.Name(), err)
		}
	}
	return nil
}

func (p *Pipeline) sortLocked() {
	sort.Slice(p.entries, func(i, j int) bool {
		pi, pj := p.entries[i].hook.Priority(), p.entries[j].hook.Priority()
		if pi != pj {
			return pi < pj
		}
		ni, nj := p.entries[i].hook.Name(), p.entries[j].hook.Name()
		if ni != nj {
			return ni < nj
		}
		return p.entries[i].id < p.entries[j].id
	})
}
