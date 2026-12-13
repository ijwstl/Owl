package channeldesktop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestDesktopAdapterLifecycleAndEvents(t *testing.T) {
	type emittedFrame struct {
		eventType string
		payload   any
	}

	var (
		mu      sync.Mutex
		emitted []emittedFrame
	)
	adapter := NewAdapter(func(eventType string, payload any) {
		mu.Lock()
		emitted = append(emitted, emittedFrame{eventType: eventType, payload: payload})
		mu.Unlock()
	})

	if adapter.ID() != "channel:desktop" {
		t.Fatalf("unexpected ID: got %q, want %q", adapter.ID(), "channel:desktop")
	}

	ok, err := adapter.VerifyOperator(context.Background(), "any-local-user")
	if err != nil || !ok {
		t.Fatalf("VerifyOperator should always return true, nil; got ok=%v err=%v", ok, err)
	}

	// DispatchInbound before Start must return ErrAdapterNotStarted.
	if err := adapter.DispatchInbound(sdk.ChannelEvent{Kind: "message", Text: "hello"}); !errors.Is(err, ErrAdapterNotStarted) {
		t.Fatalf("expected ErrAdapterNotStarted before Start, got %v", err)
	}

	var received []sdk.ChannelEvent
	if err := adapter.Start(context.Background(), func(evt sdk.ChannelEvent) {
		received = append(received, evt)
		// Verify re-entrant SendMessage inside onEvent does not deadlock.
		_ = adapter.SendMessage(context.Background(), sdk.OutboundMessage{
			SessionID: "sess-1",
			EventType: "assistant_message",
			Text:      "ack:" + evt.Text,
		})
	}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// 1. Dispatch inbound chat message.
	if err := adapter.DispatchInbound(sdk.ChannelEvent{
		ExternalChatID: "tab-1",
		SenderID:       "local",
		Kind:           "message",
		Text:           "/status",
	}); err != nil {
		t.Fatalf("DispatchInbound message failed: %v", err)
	}

	// 2. Dispatch inbound approval action.
	if err := adapter.DispatchInbound(sdk.ChannelEvent{
		ExternalChatID: "tab-1",
		SenderID:       "local",
		Kind:           "approval_action",
		Payload:        json.RawMessage(`{"approval_id":"ap-1","approved":true}`),
	}); err != nil {
		t.Fatalf("DispatchInbound approval_action failed: %v", err)
	}

	if len(received) != 2 {
		t.Fatalf("expected 2 inbound events, got %d", len(received))
	}
	if received[0].ChannelID != "channel:desktop" || received[0].Timestamp == 0 {
		t.Fatalf("expected ChannelID and Timestamp defaulted, got %+v", received[0])
	}
	if received[1].Kind != "approval_action" {
		t.Fatalf("expected approval_action kind, got %q", received[1].Kind)
	}

	// 3. Emit outbound approval card.
	req := sdk.ApprovalRequest{
		ID:         "ap-1",
		SessionID:  "sess-1",
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
		Status:     sdk.ApprovalPending,
		Summary:    json.RawMessage(`{"command":"ls"}`),
		Args:       json.RawMessage(`{"command":"ls"}`),
		SourceType: "agent",
	}
	if err := adapter.SendApprovalCard(context.Background(), req); err != nil {
		t.Fatalf("SendApprovalCard failed: %v", err)
	}

	mu.Lock()
	gotEmitted := append([]emittedFrame(nil), emitted...)
	mu.Unlock()

	if len(gotEmitted) != 3 {
		t.Fatalf("expected 3 emitted frames (2 messages + 1 approval card), got %d", len(gotEmitted))
	}
	if gotEmitted[0].eventType != "channel.message" {
		t.Fatalf("expected first frame channel.message, got %q", gotEmitted[0].eventType)
	}
	outMsg, ok := gotEmitted[0].payload.(sdk.OutboundMessage)
	if !ok || outMsg.ChannelID != "channel:desktop" || outMsg.Text != "ack:/status" {
		t.Fatalf("unexpected outbound message payload: %#v", gotEmitted[0].payload)
	}
	if gotEmitted[2].eventType != "channel.approval_card" {
		t.Fatalf("expected third frame channel.approval_card, got %q", gotEmitted[2].eventType)
	}
	gotCard, ok := gotEmitted[2].payload.(sdk.ApprovalRequest)
	if !ok || gotCard.ID != "ap-1" || gotCard.ToolName != "shell_exec" {
		t.Fatalf("unexpected approval card payload: %#v", gotEmitted[2].payload)
	}

	// 4. Stop clears active state cleanly.
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if err := adapter.DispatchInbound(sdk.ChannelEvent{Kind: "message", Text: "after-stop"}); !errors.Is(err, ErrAdapterNotStarted) {
		t.Fatalf("expected ErrAdapterNotStarted after Stop, got %v", err)
	}
	if len(received) != 2 {
		t.Fatalf("onEvent should not be invoked after Stop; received=%d", len(received))
	}
}

func TestDesktopAdapterConcurrentSafety(t *testing.T) {
	adapter := NewAdapter(func(string, any) {})
	if err := adapter.Start(context.Background(), func(sdk.ChannelEvent) {}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = adapter.DispatchInbound(sdk.ChannelEvent{Kind: "message", Text: "ping"})
				_ = adapter.SendMessage(context.Background(), sdk.OutboundMessage{Text: "pong"})
				_ = adapter.SendApprovalCard(context.Background(), sdk.ApprovalRequest{ID: "ap"})
			}
		}()
	}
	wg.Wait()
	if err := adapter.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
