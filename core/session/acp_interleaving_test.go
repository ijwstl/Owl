package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type scriptedACPRuntime struct {
	id     string
	events []sdk.RuntimeEvent
	result *sdk.RuntimeTurnResult
}

func (r *scriptedACPRuntime) ID() string   { return r.id }
func (r *scriptedACPRuntime) Kind() string { return sdk.RuntimeKindACP }
func (r *scriptedACPRuntime) Capabilities(_ context.Context) (sdk.RuntimeCapabilities, error) {
	return sdk.RuntimeCapabilities{AgentName: "ScriptedACP"}, nil
}
func (r *scriptedACPRuntime) EnsureSession(_ context.Context, spec sdk.RuntimeSessionSpec) (string, error) {
	if spec.ExternalSessionID != "" {
		return spec.ExternalSessionID, nil
	}
	return "ext-scripted-1", nil
}
func (r *scriptedACPRuntime) RunTurn(ctx context.Context, req sdk.RuntimeTurnRequest, sink sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	for _, ev := range r.events {
		if ev.RuntimeID == "" {
			ev.RuntimeID = r.id
		}
		if err := sink.Emit(ctx, ev); err != nil {
			return nil, err
		}
	}
	res := &sdk.RuntimeTurnResult{
		Status:            sdk.SessionStatusIdle,
		ExternalSessionID: "ext-scripted-1",
		StopReason:        "end_turn",
	}
	if r.result != nil {
		*res = *r.result
	}
	return res, nil
}
func (r *scriptedACPRuntime) Cancel(_ context.Context, _, _ string) error { return nil }
func (r *scriptedACPRuntime) Close(_ context.Context, _ string) error     { return nil }
func (r *scriptedACPRuntime) Shutdown(_ context.Context) error            { return nil }

func TestACPMultiStepInterleavingCommitsSeparateAssistantSegments(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	bus := NewEventBus()
	store := NewStore(db, nil, bus)

	rt := &scriptedACPRuntime{
		id: "acp-claude",
		events: []sdk.RuntimeEvent{
			{Kind: sdk.RuntimeEventThinkingDelta, Delta: "thought step 1"},
			{Kind: sdk.RuntimeEventContentDelta, Delta: "Running tools now."},
			{Kind: sdk.RuntimeEventObservedToolCall, ToolCallID: "c1", ToolName: "bash", Arguments: json.RawMessage(`{"command":"pwd"}`)},
			// Refining arguments on existing tool c1 must NOT emit a duplicate assistant segment.
			{Kind: sdk.RuntimeEventObservedToolCall, ToolCallID: "c1", ToolName: "bash", Arguments: json.RawMessage(`{"command":"pwd && ls"}`)},
			// Parallel tool c2 immediately after c1 with empty buffers must NOT emit an empty assistant segment.
			{Kind: sdk.RuntimeEventObservedToolCall, ToolCallID: "c2", ToolName: "bash", Arguments: json.RawMessage(`{"command":"date"}`)},
			{Kind: sdk.RuntimeEventObservedToolResult, ToolCallID: "c1", ToolName: "bash", Content: "/ws"},
			{Kind: sdk.RuntimeEventObservedToolResult, ToolCallID: "c2", ToolName: "bash", Content: "2026"},
			{Kind: sdk.RuntimeEventThinkingDelta, Delta: "thought step 2"},
			{Kind: sdk.RuntimeEventContentDelta, Delta: "Checking third tool."},
			{Kind: sdk.RuntimeEventObservedToolCall, ToolCallID: "c3", ToolName: "bash", Arguments: json.RawMessage(`{"command":"go version"}`)},
			{Kind: sdk.RuntimeEventObservedToolResult, ToolCallID: "c3", ToolName: "bash", Content: "go1.25"},
			{Kind: sdk.RuntimeEventThinkingDelta, Delta: "thought final"},
			{Kind: sdk.RuntimeEventContentDelta, Delta: "All three tools succeeded."},
		},
		result: &sdk.RuntimeTurnResult{
			Status:            sdk.SessionStatusIdle,
			ExternalSessionID: "ext-scripted-1",
			StopReason:        "end_turn",
			PromptTokens:      1000,
			OutputTokens:      250,
		},
	}

	sched := NewScheduler(SchedulerDeps{
		DB:    db,
		Store: store,
		Bus:   bus,
		RuntimeResolver: func(_ context.Context, id string) (sdk.AgentRuntime, error) {
			if id == rt.id {
				return rt, nil
			}
			return nil, sdk.ErrNotFound
		},
	})

	sess, err := store.CreateSession(ctx, CreateSessionInput{
		Mode:      sdk.SessionModeChat,
		RuntimeID: rt.id,
		Title:     "interleave test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	outcome, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     sess.ID,
		Content:       "run three tools",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || outcome.Err != nil {
		t.Fatalf("RunSync failed: err=%v out=%+v", err, outcome)
	}
	if outcome.Content != "All three tools succeeded." {
		t.Fatalf("unexpected outcome.Content: %q", outcome.Content)
	}

	events, err := store.ListEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}

	type summary struct {
		eventType sdk.EventType
		reasoning string
		content   string
		toolID    string
		outToks   int
	}
	var got []summary
	for _, ev := range events {
		switch ev.EventType {
		case sdk.EventAssistantMessage:
			var p AssistantMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("unmarshal assistant_message: %v", err)
			}
			got = append(got, summary{
				eventType: ev.EventType,
				reasoning: p.Reasoning,
				content:   p.Content,
				outToks:   p.OutputTokens,
			})
		case sdk.EventToolCall:
			var p ToolCallPayload
			_ = json.Unmarshal(ev.Payload, &p)
			got = append(got, summary{eventType: ev.EventType, toolID: p.ToolCallID})
		case sdk.EventToolResult:
			var p ToolResultPayload
			_ = json.Unmarshal(ev.Payload, &p)
			got = append(got, summary{eventType: ev.EventType, toolID: p.ToolCallID})
		}
	}

	want := []summary{
		{eventType: sdk.EventAssistantMessage, reasoning: "thought step 1", content: "Running tools now.", outToks: 0},
		{eventType: sdk.EventToolCall, toolID: "c1"},
		{eventType: sdk.EventToolCall, toolID: "c2"},
		{eventType: sdk.EventToolResult, toolID: "c1"},
		{eventType: sdk.EventToolResult, toolID: "c2"},
		{eventType: sdk.EventAssistantMessage, reasoning: "thought step 2", content: "Checking third tool.", outToks: 0},
		{eventType: sdk.EventToolCall, toolID: "c3"},
		{eventType: sdk.EventToolResult, toolID: "c3"},
		{eventType: sdk.EventAssistantMessage, reasoning: "thought final", content: "All three tools succeeded.", outToks: 250},
	}

	if len(got) != len(want) {
		t.Fatalf("timeline length mismatch: got %d (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("timeline[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestACPThinkingBoundarySplitsSequentialProseAndThoughts(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	bus := NewEventBus()
	store := NewStore(db, nil, bus)

	rt := &scriptedACPRuntime{
		id: "acp-codex",
		events: []sdk.RuntimeEvent{
			{Kind: sdk.RuntimeEventThinkingDelta, Delta: "first thought"},
			{Kind: sdk.RuntimeEventContentDelta, Delta: "First intermediate note."},
			{Kind: sdk.RuntimeEventThinkingDelta, Delta: "second thought"},
			{Kind: sdk.RuntimeEventContentDelta, Delta: "Final answer."},
		},
	}

	sched := NewScheduler(SchedulerDeps{
		DB:    db,
		Store: store,
		Bus:   bus,
		RuntimeResolver: func(_ context.Context, id string) (sdk.AgentRuntime, error) {
			if id == rt.id {
				return rt, nil
			}
			return nil, sdk.ErrNotFound
		},
	})

	sess, err := store.CreateSession(ctx, CreateSessionInput{
		Mode:      sdk.SessionModeChat,
		RuntimeID: rt.id,
		Title:     "thinking split test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	outcome, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     sess.ID,
		Content:       "think twice",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || outcome.Err != nil {
		t.Fatalf("RunSync failed: err=%v out=%+v", err, outcome)
	}

	events, err := store.ListEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}

	var msgs []AssistantMessagePayload
	for _, ev := range events {
		if ev.EventType == sdk.EventAssistantMessage {
			var p AssistantMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatalf("unmarshal assistant_message: %v", err)
			}
			msgs = append(msgs, p)
		}
	}

	if len(msgs) != 2 {
		t.Fatalf("expected 2 separate assistant_message segments, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Reasoning != "first thought" || msgs[0].Content != "First intermediate note." {
		t.Fatalf("unexpected first segment: %+v", msgs[0])
	}
	if msgs[1].Reasoning != "second thought" || msgs[1].Content != "Final answer." {
		t.Fatalf("unexpected second segment: %+v", msgs[1])
	}
}
