package plugin

import (
	"errors"
	"sync"

	"github.com/owl-agent/owl/pkg/sdk"
)

// Compile-time check that *Scope satisfies sdk.PluginScope.
var _ sdk.PluginScope = (*Scope)(nil)

// Scope implements sdk.PluginScope with strict LIFO reverse-order rollback and idempotent Dispose.
// Every side effect registered by a plugin (Tool, LifecycleHook, UI slot, subprocess) attaches
// its DisposeFunc here so disable, uninstall, reload, or unrecoverable crash leaves zero residue.
type Scope struct {
	pluginID  string
	mu        sync.Mutex
	disposers []sdk.DisposeFunc
	disposed  bool
}

// NewScope creates a fresh PluginScope bound to pluginID.
func NewScope(pluginID string) *Scope {
	return &Scope{pluginID: pluginID}
}

func (s *Scope) PluginID() string {
	return s.pluginID
}

// OnDispose appends fn to the LIFO cleanup stack. If the scope has already been disposed,
// fn is invoked immediately so late registrations can never leak.
func (s *Scope) OnDispose(fn sdk.DisposeFunc) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		_ = fn()
		return
	}
	s.disposers = append(s.disposers, fn)
	s.mu.Unlock()
}

// Dispose executes all registered disposers in reverse (LIFO) order exactly once.
func (s *Scope) Dispose() error {
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return nil
	}
	s.disposed = true
	fns := s.disposers
	s.disposers = nil
	s.mu.Unlock()

	var errs []error
	for i := len(fns) - 1; i >= 0; i-- {
		if err := fns[i](); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
