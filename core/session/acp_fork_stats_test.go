package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type stubExternalRuntime struct {
	id         string
	extSeq     int
	prompts    []string
	ctxUsed    int
	ctxMax     int
	promptToks int
	outputToks int
}

func (s *stubExternalRuntime) ID() string   { return s.id }
func (s *stubExternalRuntime) Kind() string { return sdk.RuntimeKindACP }
func (s *stubExternalRuntime) Capabilities(_ context.Context) (sdk.RuntimeCapabilities, error) {
	return sdk.RuntimeCapabilities{AgentName: "StubACP"}, nil
}
func (s *stubExternalRuntime) EnsureSession(_ context.Context, spec sdk.RuntimeSessionSpec) (string, error) {
	if spec.ExternalSessionID != "" {
		return spec.ExternalSessionID, nil
	}
	s.extSeq++
	return "ext-sess-" + string(rune('0'+s.extSeq)), nil
}
func (s *stubExternalRuntime) RunTurn(ctx context.Context, req sdk.RuntimeTurnRequest, sink sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	s.prompts = append(s.prompts, req.Prompt)
	extID := req.ExternalSessionID
	if extID == "" {
		s.extSeq++
		extID = "ext-sess-" + string(rune('0'+s.extSeq))
	}
	if sink != nil {
		_ = sink.Emit(ctx, sdk.RuntimeEvent{
			Kind:      sdk.RuntimeEventContentDelta,
			RuntimeID: s.id,
			Delta:     "Ack from ACP",
		})
		_ = sink.Emit(ctx, sdk.RuntimeEvent{
			Kind:              sdk.RuntimeEventUsage,
			RuntimeID:         s.id,
			ContextUsedTokens: s.ctxUsed,
			ContextMaxTokens:  s.ctxMax,
		})
	}
	return &sdk.RuntimeTurnResult{
		Status:            sdk.SessionStatusIdle,
		ExternalSessionID: extID,
		Content:           "Ack from ACP",
		PromptTokens:      s.promptToks,
		OutputTokens:      s.outputToks,
		ContextUsedTokens: s.ctxUsed,
		ContextMaxTokens:  s.ctxMax,
	}, nil
}
func (s *stubExternalRuntime) Cancel(_ context.Context, _, _ string) error { return nil }
func (s *stubExternalRuntime) Close(_ context.Context, _ string) error     { return nil }
func (s *stubExternalRuntime) Shutdown(_ context.Context) error            { return nil }

func TestACPForkHandoffAndAuthoritativeContextStats(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	bus := NewEventBus()
	store := NewStore(db, nil, bus)

	rt := &stubExternalRuntime{
		id:         "acp-claude-code",
		ctxUsed:    42500,
		ctxMax:     200000,
		promptToks: 180000, // cumulative across multiple tool sub-turns; must NOT clobber ctxUsed!
		outputToks: 1200,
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

	orig, err := store.CreateSession(ctx, CreateSessionInput{
		Mode:      sdk.SessionModeChat,
		RuntimeID: rt.id,
		Title:     "ACP Source",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Simulate two prior turns in the source ACP session.
	if _, err := store.AppendEvent(ctx, orig.ID, "r1", DefaultChannelDesktop, sdk.EventUserMessage, UserMessagePayload{
		Content: "Remember the secret code word is FALCON-42.",
	}); err != nil {
		t.Fatalf("append u1: %v", err)
	}
	a1, err := store.AppendEvent(ctx, orig.ID, "r1", DefaultChannelDesktop, sdk.EventAssistantMessage, AssistantMessagePayload{
		Content:           "Got it, I will remember FALCON-42.",
		RuntimeID:         rt.id,
		PromptTokens:      180000,
		OutputTokens:      500,
		ContextUsedTokens: 42500,
		ContextMaxTokens:  200000,
	})
	if err != nil {
		t.Fatalf("append a1: %v", err)
	}
	if err := store.SetExternalSessionID(ctx, orig.ID, "orig-ext-id"); err != nil {
		t.Fatalf("SetExternalSessionID: %v", err)
	}

	// Verify GetSessionStats uses authoritative ContextUsedTokens (42500) rather than PromptTokens+OutputTokens (180500).
	stats, err := sched.GetSessionStats(ctx, orig.ID)
	if err != nil {
		t.Fatalf("GetSessionStats: %v", err)
	}
	if stats.ContextUsedTokens != 42500 {
		t.Fatalf("expected authoritative ContextUsedTokens=42500, got %d", stats.ContextUsedTokens)
	}
	if stats.ContextMaxTokens != 200000 {
		t.Fatalf("expected ContextMaxTokens=200000, got %d", stats.ContextMaxTokens)
	}

	// Fork the ACP session from a1.
	forked, err := store.ForkSession(ctx, orig.ID, a1.ID, "ACP Forked")
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.RuntimeID != rt.id {
		t.Fatalf("expected forked runtime %s, got %s", rt.id, forked.RuntimeID)
	}
	if forked.ExternalSessionID != "" {
		t.Fatalf("expected empty external session id on fork, got %q", forked.ExternalSessionID)
	}
	// Verify directly in SQLite that sessions.external_session_id is empty right after Fork.
	var dbExtID string
	if err := db.Reader().QueryRowContext(ctx, `SELECT external_session_id FROM sessions WHERE id = ?`, forked.ID).Scan(&dbExtID); err != nil {
		t.Fatalf("query forked external_session_id: %v", err)
	}
	if dbExtID != "" {
		t.Fatalf("expected empty external_session_id in SQLite right after Fork, got %q", dbExtID)
	}

	// First turn on forked ACP session MUST include <prior_conversation_history> containing FALCON-42.
	out1, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     forked.ID,
		Content:       "What was the secret code word?",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || out1.Err != nil {
		t.Fatalf("first forked turn failed: err=%v out=%+v", err, out1)
	}
	if len(rt.prompts) != 1 {
		t.Fatalf("expected 1 prompt sent to ACP runtime, got %d", len(rt.prompts))
	}
	if !strings.Contains(rt.prompts[0], "<prior_conversation_history>") || !strings.Contains(rt.prompts[0], "FALCON-42") {
		t.Fatalf("expected forked ACP first prompt to include prior history with FALCON-42, got:\n%s", rt.prompts[0])
	}
	if !strings.Contains(rt.prompts[0], "What was the secret code word?") {
		t.Fatalf("expected forked ACP first prompt to include new question, got:\n%s", rt.prompts[0])
	}

	// Second turn on forked ACP session now has external_session_id persisted, so NO repeated handoff prefix!
	out2, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     forked.ID,
		Content:       "Follow-up question",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || out2.Err != nil {
		t.Fatalf("second forked turn failed: err=%v out=%+v", err, out2)
	}
	if len(rt.prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(rt.prompts))
	}
	if strings.Contains(rt.prompts[1], "<prior_conversation_history>") {
		t.Fatalf("expected second turn on live ACP session NOT to repeat handoff prefix, got:\n%s", rt.prompts[1])
	}

	// Stats on forked session must also report authoritative ContextUsedTokens=42500.
	forkStats, err := sched.GetSessionStats(ctx, forked.ID)
	if err != nil {
		t.Fatalf("GetSessionStats(forked): %v", err)
	}
	if forkStats.ContextUsedTokens != 42500 || forkStats.ContextMaxTokens != 200000 {
		t.Fatalf("unexpected forked stats: used=%d max=%d", forkStats.ContextUsedTokens, forkStats.ContextMaxTokens)
	}

	// Verify colliding external_session_id protection: if an ACP adapter returns the exact same
	// sessionId already owned by orig ("orig-ext-id"), Fork MUST NOT overwrite DB with a duplicate ID.
	collidingRT := &stubCollidingExternalRuntime{id: "acp-colliding", fixedExtID: "shared-fixed-id"}
	sched2 := NewScheduler(SchedulerDeps{
		DB:    db,
		Store: store,
		Bus:   bus,
		RuntimeResolver: func(_ context.Context, id string) (sdk.AgentRuntime, error) {
			if id == collidingRT.id {
				return collidingRT, nil
			}
			return nil, sdk.ErrNotFound
		},
	})
	src2, err := store.CreateSession(ctx, CreateSessionInput{Mode: sdk.SessionModeChat, RuntimeID: collidingRT.id, Title: "Src2"})
	if err != nil {
		t.Fatalf("CreateSession src2: %v", err)
	}
	_, _ = store.AppendEvent(ctx, src2.ID, "r1", DefaultChannelDesktop, sdk.EventUserMessage, UserMessagePayload{Content: "Secret is ORION-99"})
	aSrc2, _ := store.AppendEvent(ctx, src2.ID, "r1", DefaultChannelDesktop, sdk.EventAssistantMessage, AssistantMessagePayload{Content: "Noted ORION-99", RuntimeID: collidingRT.id})
	_ = store.SetExternalSessionID(ctx, src2.ID, "shared-fixed-id")

	fork2, err := store.ForkSession(ctx, src2.ID, aSrc2.ID, "Fork2")
	if err != nil {
		t.Fatalf("ForkSession fork2: %v", err)
	}
	if _, err := sched2.RunSync(ctx, SendMessageInput{SessionID: fork2.ID, Content: "Repeat secret", SourceChannel: DefaultChannelDesktop}); err != nil {
		t.Fatalf("fork2 turn1: %v", err)
	}
	var fork2Ext string
	_ = db.Reader().QueryRowContext(ctx, `SELECT external_session_id FROM sessions WHERE id = ?`, fork2.ID).Scan(&fork2Ext)
	if fork2Ext != "" {
		t.Fatalf("expected colliding external_session_id NOT persisted onto forked session, got %q", fork2Ext)
	}
	if len(collidingRT.prompts) != 1 || !strings.Contains(collidingRT.prompts[0], "ORION-99") {
		t.Fatalf("expected handoff on fork2 turn1, got %v", collidingRT.prompts)
	}
	if _, err := sched2.RunSync(ctx, SendMessageInput{SessionID: fork2.ID, Content: "Second turn", SourceChannel: DefaultChannelDesktop}); err != nil {
		t.Fatalf("fork2 turn2: %v", err)
	}
	if len(collidingRT.prompts) != 2 || strings.Contains(collidingRT.prompts[1], "<prior_conversation_history>") {
		t.Fatalf("expected turn2 on live subprocess NOT to duplicate handoff prefix, got %v", collidingRT.prompts)
	}
}

type stubCollidingExternalRuntime struct {
	id         string
	fixedExtID string
	prompts    []string
}

func (s *stubCollidingExternalRuntime) ID() string   { return s.id }
func (s *stubCollidingExternalRuntime) Kind() string { return sdk.RuntimeKindACP }
func (s *stubCollidingExternalRuntime) Capabilities(_ context.Context) (sdk.RuntimeCapabilities, error) {
	return sdk.RuntimeCapabilities{}, nil
}
func (s *stubCollidingExternalRuntime) EnsureSession(_ context.Context, _ sdk.RuntimeSessionSpec) (string, error) {
	return s.fixedExtID, nil
}
func (s *stubCollidingExternalRuntime) RunTurn(_ context.Context, req sdk.RuntimeTurnRequest, _ sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	s.prompts = append(s.prompts, req.Prompt)
	return &sdk.RuntimeTurnResult{
		Status:            sdk.SessionStatusIdle,
		ExternalSessionID: s.fixedExtID,
		Content:           "ok",
	}, nil
}
func (s *stubCollidingExternalRuntime) Cancel(_ context.Context, _, _ string) error { return nil }
func (s *stubCollidingExternalRuntime) Close(_ context.Context, _ string) error     { return nil }
func (s *stubCollidingExternalRuntime) Shutdown(_ context.Context) error            { return nil }

type stubVisionProvider struct {
	id           string
	acceptImages bool
	receivedImgs []int
}

func (p *stubVisionProvider) ID() string { return p.id }
func (p *stubVisionProvider) ListModels(_ context.Context) ([]sdk.ModelMeta, error) {
	return nil, nil
}
func (p *stubVisionProvider) Embed(_ context.Context, _ []string) ([][]float32, error) {
	return nil, nil
}
func (p *stubVisionProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	imgCount := 0
	for _, m := range req.Messages {
		imgCount += len(m.Images)
	}
	p.receivedImgs = append(p.receivedImgs, imgCount)
	if imgCount > 0 && !p.acceptImages {
		return nil, errors.New("400 Bad Request: unknown variant `image_url`, model does not support vision")
	}
	ch := make(chan sdk.ChatChunk, 2)
	ch <- sdk.ChatChunk{ContentDelta: "I processed your request.", FinishReason: "stop"}
	close(ch)
	return ch, nil
}

func TestAutoEnableVisionOnMultimodalSuccessAndTextFallback(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	cfgPath := filepath.Join(tmp, "config.json")
	cfgMgr := config.NewManager(config.Options{LocalPath: cfgPath})
	if _, err := cfgMgr.Load(ctx); err != nil {
		t.Fatalf("cfgMgr.Load: %v", err)
	}
	if _, err := cfgMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": []any{
				map[string]any{
					"id":            "prov-1",
					"name":          "Test Provider",
					"protocol":      "openai_compatible",
					"base_url":      "https://api.example.com/v1",
					"default_model": "vision-model",
					"enabled":       true,
					"models": []any{
						map[string]any{
							"id":           "vision-model",
							"name":         "Vision Model",
							"enabled":      true,
							"capabilities": map[string]any{"vision": false},
						},
						map[string]any{
							"id":           "text-only-model",
							"name":         "Text Only Model",
							"enabled":      true,
							"capabilities": map[string]any{"vision": false},
						},
					},
				},
			},
			"roles": map[string]any{
				"primary_provider_id": "prov-1",
				"primary_model":       "vision-model",
			},
		},
	}); err != nil {
		t.Fatalf("cfgMgr.Update: %v", err)
	}

	// Create a valid PNG attachment inside <DataDir>/attachments/s1/sample.png.
	attDir := filepath.Join(tmp, "attachments", "s1")
	if err := os.MkdirAll(attDir, 0o700); err != nil {
		t.Fatalf("mkdir attachments: %v", err)
	}
	imgPath := filepath.Join(attDir, "sample.png")
	png1x1 := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}
	if err := os.WriteFile(imgPath, png1x1, 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}

	bus := NewEventBus()
	store := NewStore(db, nil, bus)

	visionProv := &stubVisionProvider{id: "prov-1", acceptImages: true}
	textProv := &stubVisionProvider{id: "prov-1", acceptImages: false}

	sched := NewScheduler(SchedulerDeps{
		DB:      db,
		Store:   store,
		CfgMgr:  cfgMgr,
		Bus:     bus,
		DataDir: tmp,
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error) {
			if strings.Contains(sess.ModelOverride, "text-only-model") {
				return textProv, "text-only-model", nil
			}
			return visionProv, "vision-model", nil
		},
	})

	// 1. Multimodal model with vision switch OFF: tries sending image, succeeds, and auto-enables vision=true!
	sVision, err := store.CreateSession(ctx, CreateSessionInput{Mode: sdk.SessionModeChat, Title: "Vision Test"})
	if err != nil {
		t.Fatalf("CreateSession sVision: %v", err)
	}
	out1, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     sVision.ID,
		Content:       "[Attached Image: " + imgPath + "]\nDescribe this image",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || out1.Err != nil {
		t.Fatalf("vision turn failed: err=%v out=%+v", err, out1)
	}
	if len(visionProv.receivedImgs) != 1 || visionProv.receivedImgs[0] != 1 {
		t.Fatalf("expected vision model to receive 1 image on first attempt, got %v", visionProv.receivedImgs)
	}
	if !cfgMgr.Current().ResolveModelCapabilities("prov-1", "vision-model").Vision {
		t.Fatal("expected vision-model Capabilities.Vision to be auto-enabled after successful multimodal turn")
	}

	// Reload from disk to verify persistence in config.json.
	reloaded := config.NewManager(config.Options{LocalPath: cfgPath})
	if _, err := reloaded.Load(ctx); err != nil {
		t.Fatalf("reloaded.Load: %v", err)
	}
	if !reloaded.Current().ResolveModelCapabilities("prov-1", "vision-model").Vision {
		t.Fatal("expected auto-enabled vision=true persisted in config.json")
	}

	// 2. Text-only model with vision switch OFF: tries image -> gets 400 -> transparently retries text-only!
	sText, err := store.CreateSession(ctx, CreateSessionInput{
		Mode:          sdk.SessionModeChat,
		Title:         "Text Only Test",
		ModelOverride: "prov-1/text-only-model",
	})
	if err != nil {
		t.Fatalf("CreateSession sText: %v", err)
	}
	out2, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     sText.ID,
		Content:       "[Attached Image: " + imgPath + "]\nHello text model",
		SourceChannel: DefaultChannelDesktop,
	})
	if err != nil || out2.Err != nil {
		t.Fatalf("text-only fallback turn failed: err=%v out=%+v", err, out2)
	}
	if len(textProv.receivedImgs) != 2 || textProv.receivedImgs[0] != 1 || textProv.receivedImgs[1] != 0 {
		t.Fatalf("expected text-only model to try 1 image then transparently fallback to 0 images, got %v", textProv.receivedImgs)
	}
	if cfgMgr.Current().ResolveModelCapabilities("prov-1", "text-only-model").Vision {
		t.Fatal("expected text-only-model Capabilities.Vision to remain false after rejection")
	}

	// Subsequent turn on text-only model goes straight to text-only (cached rejection, no wasted 400 round-trip).
	if _, err := sched.RunSync(ctx, SendMessageInput{
		SessionID:     sText.ID,
		Content:       "Follow-up message",
		SourceChannel: DefaultChannelDesktop,
	}); err != nil {
		t.Fatalf("text-only follow-up failed: %v", err)
	}
	if len(textProv.receivedImgs) != 3 || textProv.receivedImgs[2] != 0 {
		t.Fatalf("expected cached rejection to skip image retry on subsequent turn, got %v", textProv.receivedImgs)
	}
}
