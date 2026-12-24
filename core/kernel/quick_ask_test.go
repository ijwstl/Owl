package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

type quickAskMockProvider struct {
	lastReq sdk.ChatRequest
	chunks  []sdk.ChatChunk
}

func (p *quickAskMockProvider) ID() string { return "mock-qa" }
func (p *quickAskMockProvider) ListModels(context.Context) ([]sdk.ModelMeta, error) {
	return nil, nil
}
func (p *quickAskMockProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}
func (p *quickAskMockProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	p.lastReq = req
	ch := make(chan sdk.ChatChunk, len(p.chunks))
	for _, c := range p.chunks {
		ch <- c
	}
	close(ch)
	return ch, nil
}

func TestQuickAskStreamEphemeralWithContextAndZeroDBPersistence(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	prov := &quickAskMockProvider{
		chunks: []sdk.ChatChunk{
			{ReasoningDelta: "checking excerpt"},
			{ContentDelta: "Short "},
			{ContentDelta: "answer!"},
		},
	}

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		SecretStore: &channelTestSecrets{data: map[string]string{}},
		ModelResolverOverride: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return prov, "mock-model", nil
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	t.Cleanup(func() { _ = k.Close() })

	// Create 1 main session with 1 message to verify read-only context injection + zero new DB rows.
	mainSess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Main Chat",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := k.Sessions.AppendEvent(ctx, mainSess.ID, "run-1", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{
		Content: "We are discussing Go concurrency patterns.",
	}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	mw := NewHTTPMiddleware(k)(http.NotFoundHandler())
	bodyBytes, _ := json.Marshal(QuickAskRequest{
		SessionID:    mainSess.ID,
		SelectedText: "sync.RWMutex vs sync.Mutex",
		Messages: []QuickAskMessage{
			{Role: "user", Content: "When should I pick RWMutex?"},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/quick-ask/stream", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/quick-ask/stream status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"content_delta":"Short "`) || !strings.Contains(body, `"done":true`) {
		t.Fatalf("unexpected SSE stream body: %s", body)
	}

	// Verify pure-text mode (zero tools), main context included, and selected_text quoted.
	if len(prov.lastReq.Tools) != 0 {
		t.Fatalf("expected zero tools in quick ask, got %d", len(prov.lastReq.Tools))
	}
	if len(prov.lastReq.Messages) < 2 ||
		!strings.Contains(prov.lastReq.Messages[0].Content, "Go concurrency patterns") ||
		!strings.Contains(prov.lastReq.Messages[0].Content, "sync.RWMutex vs sync.Mutex") {
		t.Fatalf("expected main context and quoted excerpt in system prompt, got: %+v", prov.lastReq.Messages)
	}

	// Strictly verify ZERO new sessions or session_events were persisted!
	sessionsAfter, err := k.Sessions.ListSessions(ctx, session.ListSessionsFilter{IncludeSubagents: true})
	if err != nil || len(sessionsAfter) != 1 {
		t.Fatalf("quick ask must not persist any session rows, got %d sessions (err=%v)", len(sessionsAfter), err)
	}
	eventsAfter, err := k.Sessions.ListEvents(ctx, mainSess.ID)
	if err != nil || len(eventsAfter) != 1 {
		t.Fatalf("quick ask must not persist any session_events, got %d events (err=%v)", len(eventsAfter), err)
	}
}

func TestQuickAskModelResolutionDecoupledFromACPSession(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	var seenOverride string
	prov := &quickAskMockProvider{
		chunks: []sdk.ChatChunk{{ContentDelta: "ok"}},
	}

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		SecretStore: &channelTestSecrets{data: map[string]string{}},
		ModelResolverOverride: func(_ context.Context, _ *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error) {
			seenOverride = sess.ModelOverride
			return prov, "resolved-model", nil
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	t.Cleanup(func() { _ = k.Close() })

	// Create an ACP session with a foreign model override that Owl's native provider cannot recognize.
	acpSess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:          sdk.SessionModeChat,
		Title:         "ACP Session",
		RuntimeID:     "acp-claude",
		ModelOverride: "claude-sonnet-4-6-acp-only",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Without QuickAskModel or LightModel, Quick Ask must NOT inherit ACP session's foreign ModelOverride.
	ch, err := k.StreamQuickAsk(ctx, QuickAskRequest{
		SessionID: acpSess.ID,
		Messages:  []QuickAskMessage{{Role: "user", Content: "Explain this"}},
	})
	if err != nil {
		t.Fatalf("StreamQuickAsk default fallback: %v", err)
	}
	for range ch {
	}
	if seenOverride != "" {
		t.Fatalf("expected empty virtual ModelOverride (fallback to primary), got %q", seenOverride)
	}

	// 2. When LightModel is configured, Quick Ask falls back to LightModel.
	if _, err := k.Config.Update(ctx, map[string]any{
		"models": map[string]any{
			"roles": map[string]any{
				"light_provider_id": "prov-light",
				"light_model":       "gpt-4o-mini",
			},
		},
	}); err != nil {
		t.Fatalf("Config.Update light role: %v", err)
	}
	ch, err = k.StreamQuickAsk(ctx, QuickAskRequest{
		SessionID: acpSess.ID,
		Messages:  []QuickAskMessage{{Role: "user", Content: "Explain this"}},
	})
	if err != nil {
		t.Fatalf("StreamQuickAsk light fallback: %v", err)
	}
	for range ch {
	}
	if seenOverride != "prov-light/gpt-4o-mini" {
		t.Fatalf("expected light model override, got %q", seenOverride)
	}

	// 3. When dedicated QuickAskModel is configured, it takes precedence over LightModel.
	if _, err := k.Config.Update(ctx, map[string]any{
		"models": map[string]any{
			"roles": map[string]any{
				"quick_ask_provider_id": "prov-qa",
				"quick_ask_model":       "deepseek-chat",
			},
		},
	}); err != nil {
		t.Fatalf("Config.Update quick_ask role: %v", err)
	}
	ch, err = k.StreamQuickAsk(ctx, QuickAskRequest{
		SessionID: acpSess.ID,
		Messages:  []QuickAskMessage{{Role: "user", Content: "Explain this"}},
	})
	if err != nil {
		t.Fatalf("StreamQuickAsk quick_ask role: %v", err)
	}
	for range ch {
	}
	if seenOverride != "prov-qa/deepseek-chat" {
		t.Fatalf("expected dedicated quick_ask model override, got %q", seenOverride)
	}
}
