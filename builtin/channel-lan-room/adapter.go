package channellanroom

import (
	"context"
	"errors"
	"sync"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ChannelID is the canonical channel identifier for LAN multi-Owl group rooms.
	ChannelID = "channel:lan_room"
)

// OutboundSender delivers an outbound text reply into the target LAN room (external_chat_id = room_id).
type OutboundSender func(ctx context.Context, roomID, text string) error

// Adapter implements sdk.ChannelAdapter for LAN group rooms while enforcing the Zero-RCE
// and local-only HITL approval boundary (approval cards are never sent to remote peers).
type Adapter struct {
	mu      sync.RWMutex
	sender  OutboundSender
	onEvent func(sdk.ChannelEvent)
	started bool
}

var _ sdk.ChannelAdapter = (*Adapter)(nil)

// NewAdapter constructs a LAN room ChannelAdapter backed by sender.
func NewAdapter(sender OutboundSender) *Adapter {
	return &Adapter{sender: sender}
}

func (a *Adapter) ID() string { return ChannelID }

func (a *Adapter) SetSender(sender OutboundSender) {
	a.mu.Lock()
	a.sender = sender
	a.mu.Unlock()
}

func (a *Adapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	a.mu.Lock()
	a.onEvent = onEvent
	a.started = true
	a.mu.Unlock()
	return nil
}

func (a *Adapter) Stop(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	a.mu.Lock()
	a.started = false
	a.onEvent = nil
	a.mu.Unlock()
	return nil
}

func (a *Adapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	a.mu.RLock()
	sender := a.sender
	a.mu.RUnlock()
	if sender == nil {
		return errors.New("channel-lan-room: outbound sender is not configured")
	}
	return sender(ctx, msg.ExternalChatID, msg.Text)
}

// SendApprovalCard is intentionally a no-op on LAN rooms: approvals MUST stay strictly local
// on the executing colleague's machine and are never delegated to remote peers.
func (a *Adapter) SendApprovalCard(_ context.Context, _ sdk.ApprovalRequest) error {
	return nil
}

// VerifyOperator always rejects remote approval resolution from LAN peers (local-only HITL).
func (a *Adapter) VerifyOperator(_ context.Context, _ string) (bool, error) {
	return false, nil
}
