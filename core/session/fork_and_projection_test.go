package session_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func mustPayload(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return raw
}

func TestProjectChatMessages_DefersInterleavedUserMessageAndSynthesizesCancelledTools(t *testing.T) {
	// Scenario 1: User sends a message while assistant tool_calls [tc1, tc2] are still executing.
	events := []sdk.SessionEvent{
		{ID: "e1", Seq: 1, EventType: sdk.EventUserMessage, Payload: mustPayload(t, session.UserMessagePayload{Content: "run checks"})},
		{ID: "e2", Seq: 2, EventType: sdk.EventAssistantMessage, Payload: mustPayload(t, session.AssistantMessagePayload{
			Content: "running tools",
			ToolCalls: []sdk.ToolCall{
				{ID: "tc1", Name: "shell_exec", Arguments: json.RawMessage(`{"command":"echo 1"}`)},
				{ID: "tc2", Name: "shell_exec", Arguments: json.RawMessage(`{"command":"echo 2"}`)},
			},
		})},
		// User interrupts mid-batch!
		{ID: "e3", Seq: 3, EventType: sdk.EventUserMessage, Payload: mustPayload(t, session.UserMessagePayload{Content: "also check git status"})},
		{ID: "e4", Seq: 4, EventType: sdk.EventToolResult, Payload: mustPayload(t, session.ToolResultPayload{ToolCallID: "tc1", ToolName: "shell_exec", Content: "1"})},
		{ID: "e5", Seq: 5, EventType: sdk.EventToolResult, Payload: mustPayload(t, session.ToolResultPayload{ToolCallID: "tc2", ToolName: "shell_exec", Content: "2"})},
	}

	msgs, pending := session.ProjectChatMessages(events)
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending calls, got %d", len(pending))
	}
	wantRoles := []string{"user", "assistant", "tool", "tool", "user"}
	if len(msgs) != len(wantRoles) {
		t.Fatalf("expected %d messages (%v), got %d: %+v", len(wantRoles), wantRoles, len(msgs), msgs)
	}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Fatalf("msg[%d].Role = %q, want %q (all=%+v)", i, msgs[i].Role, want, msgs)
		}
	}
	if msgs[2].ToolCallID != "tc1" || msgs[3].ToolCallID != "tc2" || msgs[4].Content != "also check git status" {
		t.Fatalf("unexpected projected order: %+v", msgs)
	}

	// Scenario 2: Tool tc2 was cancelled (no tool_result event), then user asks a new question.
	cancelledEvents := []sdk.SessionEvent{
		events[0],
		events[1],
		events[3], // only tc1 returned
		{ID: "e6", Seq: 4, EventType: sdk.EventUserMessage, Payload: mustPayload(t, session.UserMessagePayload{Content: "next question"})},
	}
	msgs2, _ := session.ProjectChatMessages(cancelledEvents)
	msgs2 = session.SanitizeMessagesForLLM(msgs2)
	if len(msgs2) != 5 {
		t.Fatalf("expected 5 sanitized messages (including synthetic tool result for tc2), got %d: %+v", len(msgs2), msgs2)
	}
	if msgs2[2].Role != "tool" || msgs2[2].ToolCallID != "tc1" ||
		msgs2[3].Role != "tool" || msgs2[3].ToolCallID != "tc2" ||
		msgs2[4].Role != "user" || msgs2[4].Content != "next question" {
		t.Fatalf("unexpected sanitized sequence: %+v", msgs2)
	}
}

func TestForkSession_ClonesActiveBranchUpToEvent(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	src, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:           sdk.SessionModeChat,
		Title:          "Original Chat",
		ModelOverride:  "prov/model-a",
		ApprovalPolicy: sdk.SessionApprovalSmart,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ev1, err := env.store.AppendEvent(ctx, src.ID, "r1", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{Content: "q1"})
	if err != nil {
		t.Fatalf("append ev1: %v", err)
	}
	ev2, err := env.store.AppendEvent(ctx, src.ID, "r1", session.DefaultChannelDesktop, sdk.EventAssistantMessage, session.AssistantMessagePayload{Content: "a1"})
	if err != nil {
		t.Fatalf("append ev2: %v", err)
	}
	if _, err := env.store.AppendEvent(ctx, src.ID, "r2", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{Content: "q2"}); err != nil {
		t.Fatalf("append ev3: %v", err)
	}
	_ = ev1

	forked, err := env.store.ForkSession(ctx, src.ID, ev2.ID, "Original Chat (Fork)")
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.ID == src.ID {
		t.Fatalf("forked session must have a new ID")
	}
	if forked.ModelOverride != "prov/model-a" || forked.ApprovalPolicy != sdk.SessionApprovalSmart {
		t.Fatalf("forked session did not preserve metadata: %+v", forked)
	}

	forkedEvents, err := env.store.ListActiveBranchEvents(ctx, forked.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	if len(forkedEvents) != 2 {
		t.Fatalf("expected 2 cloned events up to ev2, got %d", len(forkedEvents))
	}
	if forkedEvents[0].ID == ev1.ID || forkedEvents[1].ID == ev2.ID {
		t.Fatalf("forked events must have fresh independent IDs")
	}
	if forked.HeadEventID != forkedEvents[1].ID {
		t.Fatalf("expected HeadEventID=%s, got %s", forkedEvents[1].ID, forked.HeadEventID)
	}
}

func TestRewindToBeforeEvent_RestoresStateAndAcceptsNewMessages(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Rewind Test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	u1, err := env.store.AppendEvent(ctx, sess.ID, "r1", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{Content: "first question"})
	if err != nil {
		t.Fatalf("append u1: %v", err)
	}
	a1, err := env.store.AppendEvent(ctx, sess.ID, "r1", session.DefaultChannelDesktop, sdk.EventAssistantMessage, session.AssistantMessagePayload{Content: "first answer"})
	if err != nil {
		t.Fatalf("append a1: %v", err)
	}
	u2, err := env.store.AppendEvent(ctx, sess.ID, "r2", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{Content: "typo second question"})
	if err != nil {
		t.Fatalf("append u2: %v", err)
	}
	if _, err := env.store.AppendEvent(ctx, sess.ID, "r2", session.DefaultChannelDesktop, sdk.EventAssistantMessage, session.AssistantMessagePayload{Content: "second answer"}); err != nil {
		t.Fatalf("append a2: %v", err)
	}

	// Attempting to recall an assistant_message must fail.
	if _, err := env.store.RewindToBeforeEvent(ctx, sess.ID, a1.ID); err == nil {
		t.Fatalf("expected error when recalling non-user_message event")
	}

	// Rewind to before u2 -> deletes u2 + a2, restores u2 content, resets head_event_id to a1.
	res, err := env.store.RewindToBeforeEvent(ctx, sess.ID, u2.ID)
	if err != nil {
		t.Fatalf("RewindToBeforeEvent(u2): %v", err)
	}
	if res.RestoredContent != "typo second question" {
		t.Fatalf("RestoredContent = %q, want %q", res.RestoredContent, "typo second question")
	}
	if res.DeletedCount != 2 {
		t.Fatalf("DeletedCount = %d, want 2", res.DeletedCount)
	}
	if res.Session.HeadEventID != a1.ID {
		t.Fatalf("HeadEventID = %q, want %q", res.Session.HeadEventID, a1.ID)
	}

	remaining, err := env.store.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	if len(remaining) != 2 || remaining[0].ID != u1.ID || remaining[1].ID != a1.ID {
		t.Fatalf("unexpected remaining events after rewind: %+v", remaining)
	}

	// Appending a replacement message after rewind must succeed with continuous parent_event_id & seq.
	u2Fixed, err := env.store.AppendEvent(ctx, sess.ID, "r3", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{Content: "fixed second question"})
	if err != nil {
		t.Fatalf("append replacement u2: %v", err)
	}
	if u2Fixed.ParentEventID != a1.ID || u2Fixed.Seq != 3 {
		t.Fatalf("unexpected replacement event link: seq=%d parent=%s", u2Fixed.Seq, u2Fixed.ParentEventID)
	}

	// Rewinding to the very first user message empties the session cleanly.
	resAll, err := env.store.RewindToBeforeEvent(ctx, sess.ID, u1.ID)
	if err != nil {
		t.Fatalf("RewindToBeforeEvent(u1): %v", err)
	}
	if resAll.RestoredContent != "first question" || resAll.Session.HeadEventID != "" {
		t.Fatalf("unexpected full rewind result: %+v", resAll)
	}
	emptyEvs, err := env.store.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil || len(emptyEvs) != 0 {
		t.Fatalf("expected 0 events after full rewind, got len=%d err=%v", len(emptyEvs), err)
	}
}

func TestSessionThinkingEffortPersistenceForkAndRuntimeReset(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:           sdk.SessionModeChat,
		Title:          "Thinking Test",
		ModelOverride:  "deepseek/deepseek-v4-pro",
		ThinkingEffort: "high",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.ThinkingEffort != "high" {
		t.Fatalf("expected initial ThinkingEffort=high, got %q", sess.ThinkingEffort)
	}

	if err := env.store.SetModelAndThinkingEffort(ctx, sess.ID, "dashscope/qwen4-max", "xhigh"); err != nil {
		t.Fatalf("SetModelAndThinkingEffort: %v", err)
	}
	loaded, err := env.store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if loaded.ModelOverride != "dashscope/qwen4-max" || loaded.ThinkingEffort != "xhigh" {
		t.Fatalf("unexpected persisted override/effort: model=%q effort=%q", loaded.ModelOverride, loaded.ThinkingEffort)
	}

	// Fork must preserve ThinkingEffort alongside ModelOverride.
	forked, err := env.store.ForkSession(ctx, sess.ID, "", "Forked Thinking")
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.ThinkingEffort != "xhigh" || forked.ModelOverride != "dashscope/qwen4-max" {
		t.Fatalf("expected forked session to preserve effort=xhigh, got model=%q effort=%q", forked.ModelOverride, forked.ThinkingEffort)
	}

	// Switching runtime must clear stale model_override and thinking_effort.
	if err := env.store.SetRuntimeID(ctx, sess.ID, "codex-acp"); err != nil {
		t.Fatalf("SetRuntimeID: %v", err)
	}
	afterRuntimeSwitch, err := env.store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after runtime switch: %v", err)
	}
	if afterRuntimeSwitch.ModelOverride != "" || afterRuntimeSwitch.ThinkingEffort != "" {
		t.Fatalf("expected runtime switch to clear model_override & thinking_effort, got model=%q effort=%q", afterRuntimeSwitch.ModelOverride, afterRuntimeSwitch.ThinkingEffort)
	}
}
