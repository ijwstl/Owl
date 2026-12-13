package channeldesktop

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ChannelID is the canonical identifier for Owl's local desktop UI channel.
	ChannelID = "channel:desktop"

	// EventChannelMessage is emitted via DesktopEmitter when Core pushes a message or sync event.
	EventChannelMessage = "channel.message"

	// EventChannelApprovalCard is emitted via DesktopEmitter when Core requests HITL approval.
	EventChannelApprovalCard = "channel.approval_card"
)

// ErrAdapterNotStarted indicates DispatchInbound was called before Start or after Stop.
var ErrAdapterNotStarted = errors.New("channel-desktop: adapter is not started")

// DesktopEmitter bridges outbound channel events to the desktop shell (e.g. Wails v3 events or SSE).
type DesktopEmitter func(eventType string, payload any)

// Adapter implements sdk.ChannelAdapter for Owl's built-in desktop frontend.
// It depends strictly on the Go standard library and pkg/sdk.
type Adapter struct {
	mu      sync.RWMutex
	emitter DesktopEmitter
	onEvent func(sdk.ChannelEvent)
	started bool
}

var _ sdk.ChannelAdapter = (*Adapter)(nil)

// NewAdapter creates a local desktop ChannelAdapter wired to emitter.
// emitter may be nil and attached later via SetEmitter.
func NewAdapter(emitter DesktopEmitter) *Adapter {
	return &Adapter{
		emitter: emitter,
	}
}

// ID returns "channel:desktop".
func (a *Adapter) ID() string {
	return ChannelID
}

// SetEmitter replaces the outbound DesktopEmitter safely at runtime.
func (a *Adapter) SetEmitter(emitter DesktopEmitter) {
	a.mu.Lock()
	a.emitter = emitter
	a.mu.Unlock()
}

// Start activates the desktop adapter and registers the inbound event callback.
func (a *Adapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.onEvent = onEvent
	a.started = true
	a.mu.Unlock()
	return nil
}

// Stop deactivates the desktop adapter and clears its inbound callback cleanly.
func (a *Adapter) Stop(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.started = false
	a.onEvent = nil
	a.mu.Unlock()
	return nil
}

// SendMessage emits "channel.message" to the desktop frontend via DesktopEmitter.
func (a *Adapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if msg.ChannelID == "" {
		msg.ChannelID = ChannelID
	}

	a.mu.RLock()
	emitter := a.emitter
	a.mu.RUnlock()

	if emitter != nil {
		emitter(EventChannelMessage, msg)
	}
	return nil
}

// SendApprovalCard emits "channel.approval_card" to the desktop frontend via DesktopEmitter.
func (a *Adapter) SendApprovalCard(ctx context.Context, req sdk.ApprovalRequest) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	a.mu.RLock()
	emitter := a.emitter
	a.mu.RUnlock()

	if emitter != nil {
		emitter(EventChannelApprovalCard, req)
	}
	return nil
}

// VerifyOperator always returns true for the local desktop owner.
func (a *Adapter) VerifyOperator(_ context.Context, _ string) (bool, error) {
	return true, nil
}

// DispatchInbound injects an inbound message, slash command, or approval action from
// the desktop bridge into the registered Gateway onEvent callback.
func (a *Adapter) DispatchInbound(evt sdk.ChannelEvent) error {
	a.mu.RLock()
	started := a.started
	cb := a.onEvent
	a.mu.RUnlock()

	if !started || cb == nil {
		return ErrAdapterNotStarted
	}
	if evt.ChannelID == "" {
		evt.ChannelID = ChannelID
	}
	if evt.Timestamp == 0 {
		evt.Timestamp = time.Now().UnixMilli()
	}

	cb(evt)
	return nil
}
