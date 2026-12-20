package channellanroom

import (
	"context"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestAdapterBoundaryAndOutbound(t *testing.T) {
	ctx := context.Background()
	var gotRoom, gotText string
	a := NewAdapter(func(_ context.Context, roomID, text string) error {
		gotRoom = roomID
		gotText = text
		return nil
	})
	if a.ID() != ChannelID {
		t.Fatalf("unexpected channel id: %s", a.ID())
	}
	if err := a.Start(ctx, nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := a.SendMessage(ctx, sdk.OutboundMessage{
		ExternalChatID: "room_123",
		Text:           "hello lan",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if gotRoom != "room_123" || gotText != "hello lan" {
		t.Fatalf("unexpected outbound: room=%q text=%q", gotRoom, gotText)
	}
	if ok, err := a.VerifyOperator(ctx, "remote-peer"); err != nil || ok {
		t.Fatalf("remote peer must never be verified as local approval operator: ok=%v err=%v", ok, err)
	}
	if err := a.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
