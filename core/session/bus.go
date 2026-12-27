package session

import (
	"sync"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// BusEventStreamDelta carries transient high-frequency LLM token/reasoning chunks.
	BusEventStreamDelta = "session.stream_delta"

	// BusEventEventAppended is published after an immutable session_events row is committed.
	BusEventEventAppended = "session.event_appended"

	// BusEventApprovalUpdated is published when an approval ticket is created, resolved, or cancelled.
	// For bubbled subagent approvals, SessionID is the child origin session and RootSessionID is the root session.
	BusEventApprovalUpdated = "session.approval_updated"

	// BusEventStatusChanged is published when a session transitions between idle/running/waiting_approval/error.
	BusEventStatusChanged = "session.status_changed"

	// BusEventJobLogChunk carries live streamed stdout/stderr chunks from a background shell job.
	BusEventJobLogChunk = "session.job_log_chunk"

	// BusEventJobUpdated is published when a background job completes, fails, is cancelled, or is interrupted.
	BusEventJobUpdated = "session.job_updated"

	// BusEventJobPromotePrompt is published during the final countdown window before a long-running
	// shell command auto-promotes to background, letting the UI offer Promote / Extend / Block Wait.
	BusEventJobPromotePrompt = "session.job_promote_prompt"

	// BusEventSessionUpdated is published when session metadata (e.g. auto-generated title,
	// approval_policy, model_override, incognito) changes so all connected UI clients update live.
	BusEventSessionUpdated = "session.updated"

	// BusEventTerminalOutput carries live UTF-8 decoded output chunks from an embedded terminal tab.
	BusEventTerminalOutput = "terminal.output"

	// BusEventTerminalStatus carries terminal tab lifecycle changes (running / exited).
	BusEventTerminalStatus = "terminal.status"

	// BusEventPluginUpdated is published whenever a runtime plugin changes status/config/enabled state.
	BusEventPluginUpdated = "plugin.updated"

	// BusEventPluginToast is published when an external plugin calls host.ui.toast.
	BusEventPluginToast = "plugin.toast"

	// BusEventSlotsUpdated is published whenever active plugin UI slot registrations change.
	BusEventSlotsUpdated = "slots.updated"

	// BusEventMarketUpdated is published whenever marketplace sources or market plugins change.
	BusEventMarketUpdated = "market.updated"

	// BusEventWindowFilesDropped is published by the native desktop shell when OS files are dropped onto the window.
	BusEventWindowFilesDropped = "window.files_dropped"

	// BusEventAppNavigate requests the main desktop UI to switch view or open a specific session/action
	// (e.g. from the macOS menu bar tray popover window).
	BusEventAppNavigate = "app.navigate"

	// BusEventChannelUpdated is published whenever a messaging channel changes config, status, or bindings.
	BusEventChannelUpdated = "channel.updated"

	// BusEventRuntimeUpdated is published whenever an agent runtime configuration changes.
	BusEventRuntimeUpdated = "runtime.updated"

	// BusEventLANRoomUpdated is published when a LAN group room is created, joined, updated, or dissolved.
	BusEventLANRoomUpdated = "lan_room.updated"

	// BusEventLANRoomPeerUpdated is published when a peer's presence/card/state changes in a LAN group room.
	BusEventLANRoomPeerUpdated = "lan_room.peer_updated"

	// BusEventLANRoomDraftPending is published when an outbound LAN agent reply or ask-mode task awaits local confirmation.
	BusEventLANRoomDraftPending = "lan_room.draft_pending"

	// BusEventLANRoomBoardUpdated is published when a room's pinned SSOT board changes.
	BusEventLANRoomBoardUpdated = "lan_room.board_updated"

	// BusEventLANRoomTopicChanged is published when a room switches or restores its active topic.
	BusEventLANRoomTopicChanged = "lan_room.topic_changed"

	// BusEventLANRoomMessageAdded is published when a new sequenced group message arrives in a room.
	BusEventLANRoomMessageAdded = "lan_room.message_added"

	// BusEventHostStatusChanged is published when a paired remote Owl host changes status or metadata.
	BusEventHostStatusChanged = "host.status_changed"

	// BusEventHostEvent relays a real-time SSE event from a paired remote Owl host to the local UI.
	BusEventHostEvent = "host.event"

	// BusEventConfigUpdated is published when effective configuration changes asynchronously
	// (e.g. auto-enabling multimodal vision after a successful image request).
	BusEventConfigUpdated = "config.updated"
)

// BusEvent is a real-time frame delivered across subscribed Desktop UI and IM channels.
type BusEvent struct {
	Type          string `json:"type"`
	SessionID     string `json:"session_id"`
	RootSessionID string `json:"root_session_id,omitempty"`
	Payload       any    `json:"payload,omitempty"`
	Timestamp     int64  `json:"timestamp"`
}

// StreamDeltaPayload is emitted with BusEventStreamDelta during streaming LLM responses.
type StreamDeltaPayload struct {
	SessionID      string  `json:"session_id"`
	RunID          string  `json:"run_id,omitempty"`
	ContentDelta   string  `json:"content_delta,omitempty"`
	ReasoningDelta string  `json:"reasoning_delta,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	FirstTokenMs   int64   `json:"first_token_ms,omitempty"`
	TokensPerSec   float64 `json:"tokens_per_sec,omitempty"`
}

// StatusChangedPayload is emitted with BusEventStatusChanged whenever session status updates.
type StatusChangedPayload struct {
	SessionID string            `json:"session_id"`
	Status    sdk.SessionStatus `json:"status"`
	Error     string            `json:"error,omitempty"`
}

// JobLogChunkPayload is emitted with BusEventJobLogChunk for live background job terminal output.
type JobLogChunkPayload struct {
	JobID     string `json:"job_id"`
	SessionID string `json:"session_id"`
	Chunk     string `json:"chunk"`
}

type busSubscription struct {
	id        uint64
	sessionID string
	fn        func(BusEvent)
}

// EventBus is a thread-safe in-process pub/sub bus for session stream deltas, persisted
// event notifications, approval updates, status transitions, and background job updates.
type EventBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]busSubscription
}

// NewEventBus constructs an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{
		subs: make(map[uint64]busSubscription),
	}
}

// Subscribe registers fn to receive BusEvents for sessionID.
// Passing sessionID == "" subscribes to events across ALL sessions.
// Subscribers to a root session also receive bubbled events whose RootSessionID matches sessionID.
// The returned sdk.DisposeFunc cleanly and idempotently unsubscribes fn.
func (b *EventBus) Subscribe(sessionID string, fn func(BusEvent)) sdk.DisposeFunc {
	if b == nil || fn == nil {
		return func() error { return nil }
	}

	b.mu.Lock()
	b.nextID++
	subID := b.nextID
	b.subs[subID] = busSubscription{
		id:        subID,
		sessionID: sessionID,
		fn:        fn,
	}
	b.mu.Unlock()

	var once sync.Once
	return func() error {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, subID)
			b.mu.Unlock()
		})
		return nil
	}
}

// Publish snapshots all matching subscribers and delivers evt outside the bus lock
// with per-subscriber panic recovery so a faulty listener cannot disrupt core execution.
func (b *EventBus) Publish(evt BusEvent) {
	if b == nil {
		return
	}
	if evt.Timestamp == 0 {
		evt.Timestamp = time.Now().UnixMilli()
	}

	b.mu.RLock()
	matched := make([]func(BusEvent), 0, len(b.subs))
	for _, sub := range b.subs {
		if sub.sessionID == "" ||
			sub.sessionID == evt.SessionID ||
			(evt.RootSessionID != "" && sub.sessionID == evt.RootSessionID) {
			matched = append(matched, sub.fn)
		}
	}
	b.mu.RUnlock()

	for _, fn := range matched {
		deliverBusEventSafe(fn, evt)
	}
}

func deliverBusEventSafe(fn func(BusEvent), evt BusEvent) {
	defer func() {
		_ = recover()
	}()
	fn(evt)
}
