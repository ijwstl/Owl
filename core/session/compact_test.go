package session

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type fakeCompactProvider struct {
	summaryText string
	lastReq     sdk.ChatRequest
}

func (f *fakeCompactProvider) ID() string   { return "fake-compact" }
func (f *fakeCompactProvider) Name() string { return "Fake Compact" }

func (f *fakeCompactProvider) ListModels(_ context.Context) ([]sdk.ModelMeta, error) {
	return nil, nil
}

func (f *fakeCompactProvider) Embed(_ context.Context, _ []string) ([][]float32, error) {
	return nil, nil
}

func (f *fakeCompactProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	f.lastReq = req
	ch := make(chan sdk.ChatChunk, 2)
	ch <- sdk.ChatChunk{ContentDelta: f.summaryText}
	ch <- sdk.ChatChunk{FinishReason: "stop"}
	close(ch)
	return ch, nil
}

func TestCompactSession_ProjectionAndStatsDrop(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	bus := NewEventBus()
	store := NewStore(db, nil, bus)
	fakeProv := &fakeCompactProvider{
		summaryText: "<think>internal</think>1. Goal: refactor auth module.\n2. Completed: updated login.go and jwt.go.\n3. Next: add unit tests.",
	}
	sched := NewScheduler(SchedulerDeps{
		DB:      db,
		Store:   store,
		Bus:     bus,
		DataDir: tmp,
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, _ *sdk.Session) (sdk.ModelProvider, string, error) {
			return fakeProv, "test-model", nil
		},
	})

	sess, err := store.CreateSession(ctx, CreateSessionInput{Mode: sdk.SessionModeChat, Title: "Long Session"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Empty session cannot be compacted yet.
	if _, err := sched.CompactSession(ctx, sess.ID, ""); err != ErrNothingToCompact {
		t.Fatalf("expected ErrNothingToCompact on empty session, got %v", err)
	}

	// Seed 3 verbose turns so the latest turn stays verbatim and turns 1-2 get compacted.
	longText := strings.Repeat("detailed historical discussion about authentication middleware and jwt verification ", 40)
	for i := 1; i <= 3; i++ {
		if _, err := store.AppendEvent(ctx, sess.ID, "run-1", DefaultChannelDesktop, sdk.EventUserMessage, UserMessagePayload{
			Content: "Turn question " + string(rune('0'+i)) + ": " + longText,
		}); err != nil {
			t.Fatalf("append user %d: %v", i, err)
		}
		if _, err := store.AppendEvent(ctx, sess.ID, "run-1", DefaultChannelDesktop, sdk.EventAssistantMessage, AssistantMessagePayload{
			Content:      "Turn answer " + string(rune('0'+i)) + ": " + longText,
			PromptTokens: 45000,
			OutputTokens: 2000,
			Model:        "test-model",
		}); err != nil {
			t.Fatalf("append assistant %d: %v", i, err)
		}
	}

	beforeStats, err := sched.GetSessionStats(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSessionStats before: %v", err)
	}
	if beforeStats.ContextUsedTokens != 47000 {
		t.Fatalf("expected pre-compact ContextUsedTokens=47000, got %d", beforeStats.ContextUsedTokens)
	}

	res, err := sched.CompactSession(ctx, sess.ID, "preserve file paths")
	if err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	if strings.Contains(res.Summary, "<think>") {
		t.Fatalf("expected <think> tag stripped from summary, got %q", res.Summary)
	}
	if !strings.Contains(fakeProv.lastReq.Messages[1].Content, "preserve file paths") {
		t.Fatalf("expected focus instruction forwarded to summarizer prompt")
	}
	if res.KeptRecentMessages != 2 {
		t.Fatalf("expected last user+assistant turn (2 msgs) kept verbatim, got %d", res.KeptRecentMessages)
	}
	if res.EstimatedAfterTokens >= res.EstimatedBeforeTokens {
		t.Fatalf("expected token drop after compaction: before=%d after=%d", res.EstimatedBeforeTokens, res.EstimatedAfterTokens)
	}

	// Verify ProjectChatMessages produces [summary_user, summary_ack, turn3_user, turn3_assistant].
	events, err := store.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	projected, _ := ProjectChatMessages(events)
	if len(projected) != 4 {
		t.Fatalf("expected 4 projected messages after compaction, got %d", len(projected))
	}
	if projected[0].Role != "user" || !strings.Contains(projected[0].Content, "updated login.go") {
		t.Fatalf("unexpected preamble user msg: %+v", projected[0])
	}
	if projected[1].Role != "assistant" {
		t.Fatalf("expected synthetic assistant ack at index 1, got %+v", projected[1])
	}
	if projected[2].Role != "user" || !strings.Contains(projected[2].Content, "Turn question 3") {
		t.Fatalf("expected turn 3 user kept verbatim, got %+v", projected[2])
	}

	// Verify GetSessionStats immediately drops ContextUsedTokens after compaction.
	afterStats, err := sched.GetSessionStats(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSessionStats after: %v", err)
	}
	if afterStats.ContextUsedTokens >= beforeStats.ContextUsedTokens {
		t.Fatalf("expected GetSessionStats ContextUsedTokens to drop: before=%d after=%d", beforeStats.ContextUsedTokens, afterStats.ContextUsedTokens)
	}
}
